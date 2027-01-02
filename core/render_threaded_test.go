//go:build !wasm && !android && !ios

package core

import (
	"context"
	"errors"
	"image"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// ---------------------------------------------------------------------------
// Deterministic test harness for threadedRenderExecutor
// ---------------------------------------------------------------------------

type spyNativeSignal struct {
	inner        *chanSignal
	closed       atomic.Bool
	postCloseOps atomic.Int32
	signalCalls  atomic.Int32
	resetCalls   atomic.Int32
	waitCalls    atomic.Int32
	closeCalls   atomic.Int32
	onWait       func()
	hookMu       sync.Mutex
	onSignal     func()
	onClose      func()
}

func newSpyNativeSignal() *spyNativeSignal {
	return &spyNativeSignal{inner: newChanSignal()}
}

func (s *spyNativeSignal) setSignalHooks(onSignal, onClose func()) {
	s.hookMu.Lock()
	s.onSignal = onSignal
	s.onClose = onClose
	s.hookMu.Unlock()
}

func (s *spyNativeSignal) Signal() {
	if s.closed.Load() {
		s.postCloseOps.Add(1)
	}
	s.signalCalls.Add(1)
	s.inner.Signal()
	s.hookMu.Lock()
	cb := s.onSignal
	s.hookMu.Unlock()
	if cb != nil {
		cb()
	}
}

func (s *spyNativeSignal) Reset() {
	if s.closed.Load() {
		s.postCloseOps.Add(1)
	}
	s.resetCalls.Add(1)
	s.inner.Reset()
}

func (s *spyNativeSignal) WaitOnUIThread(timeout time.Duration) bool {
	if s.closed.Load() {
		s.postCloseOps.Add(1)
	}
	s.waitCalls.Add(1)
	if s.onWait != nil {
		s.onWait()
	}
	if s.closed.Load() {
		s.postCloseOps.Add(1)
	}
	return s.inner.WaitOnUIThread(timeout)
}

func (s *spyNativeSignal) Close() {
	s.closed.Store(true)
	s.closeCalls.Add(1)
	s.inner.Close()
	s.hookMu.Lock()
	cb := s.onClose
	s.hookMu.Unlock()
	if cb != nil {
		cb()
	}
}

type threadedFakePlatform struct {
	*fakeRealPlatform
	abandonedCalls  atomic.Int32
	flushDestroyCnt atomic.Int32
	newSignalCnt    atomic.Int32
	requiresInline  bool
	signals         []*spyNativeSignal
	sigMu           sync.Mutex
	wakeCh          chan struct{}

	// Optional UI-thread-only synchronous Post dispatch: cross-thread render
	// posts still enqueue onto the UI loop so UI-exclusive state stays race-free.
	syncPostOnUIThread bool
	uiApp              *App
	onPost             func()
	onMarkAbandoned    func()
}

func newThreadedFakePlatform() *threadedFakePlatform {
	return &threadedFakePlatform{
		fakeRealPlatform: newFakeRealPlatform(),
		wakeCh:           make(chan struct{}, 1),
	}
}

func (p *threadedFakePlatform) MarkRenderThreadAbandoned() {
	p.abandonedCalls.Add(1)
	if p.onMarkAbandoned != nil {
		p.onMarkAbandoned()
	}
}

func (p *threadedFakePlatform) FlushPendingDestroys() {
	p.flushDestroyCnt.Add(1)
}

func (p *threadedFakePlatform) RequiresInlinePresentation() bool {
	return p.requiresInline
}

func (p *threadedFakePlatform) NewSignal() (platform.NativeSignal, error) {
	p.newSignalCnt.Add(1)
	s := newSpyNativeSignal()
	p.sigMu.Lock()
	p.signals = append(p.signals, s)
	p.sigMu.Unlock()
	return s, nil
}

func (p *threadedFakePlatform) lastSignal() *spyNativeSignal {
	p.sigMu.Lock()
	defer p.sigMu.Unlock()
	if len(p.signals) == 0 {
		return nil
	}
	return p.signals[len(p.signals)-1]
}

func (p *threadedFakePlatform) Post(fn func()) {
	if fn == nil {
		return
	}
	if p.onPost != nil {
		p.onPost()
	}
	if p.syncPostOnUIThread && p.uiApp != nil && p.uiApp.isSameGoroutineAsCreator() {
		fn()
		return
	}
	p.fakeRealPlatform.Post(fn)
	select {
	case p.wakeCh <- struct{}{}:
	default:
	}
}

func (p *threadedFakePlatform) drainUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		p.drainPosts()
		if cond() {
			return
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			t.Fatal("timed out waiting for threaded renderer condition")
		}
		wait := min(rem, 5*time.Millisecond)
		timer := time.NewTimer(wait)
		select {
		case <-p.wakeCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func requireThreadedExec(tb testing.TB, h *realAppHost) *threadedRenderExecutor {
	tb.Helper()
	exec, ok := h.exec.impl.(*threadedRenderExecutor)
	if !ok || exec == nil {
		tb.Fatalf("expected *threadedRenderExecutor, got %T", h.exec.impl)
	}
	return exec
}

// Wrap fakeRealPlatform without exposing ShutdownCoordinator.
type barePlatformWithoutCoordinator struct {
	inner          *fakeRealPlatform
	abandonedCalls atomic.Int32
}

func (p *barePlatformWithoutCoordinator) Run(ready func()) error { return p.inner.Run(ready) }
func (p *barePlatformWithoutCoordinator) Quit()                  { p.inner.Quit() }
func (p *barePlatformWithoutCoordinator) Post(fn func())         { p.inner.Post(fn) }
func (p *barePlatformWithoutCoordinator) SetAppHandler(h platform.AppHandler) {
	p.inner.SetAppHandler(h)
}
func (p *barePlatformWithoutCoordinator) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	return p.inner.NewWindow(opts, h)
}
func (p *barePlatformWithoutCoordinator) DoubleClickInterval() time.Duration {
	return p.inner.DoubleClickInterval()
}
func (p *barePlatformWithoutCoordinator) ReadClipboard() (string, bool) {
	return p.inner.ReadClipboard()
}
func (p *barePlatformWithoutCoordinator) WriteClipboard(s string) { p.inner.WriteClipboard(s) }
func (p *barePlatformWithoutCoordinator) OpenFiles(ctx context.Context, opts platform.OpenOptions, done func([]string, error)) {
	p.inner.OpenFiles(ctx, opts, done)
}
func (p *barePlatformWithoutCoordinator) SaveFile(ctx context.Context, opts platform.SaveOptions, done func(string, error)) {
	p.inner.SaveFile(ctx, opts, done)
}
func (p *barePlatformWithoutCoordinator) SetMenus(menus []platform.Menu, onAction func(string)) {
	p.inner.SetMenus(menus, onAction)
}
func (p *barePlatformWithoutCoordinator) MotionMode(override bool) platform.MotionMode {
	return p.inner.MotionMode(override)
}
func (p *barePlatformWithoutCoordinator) DarkAppearance() bool { return p.inner.DarkAppearance() }
func (p *barePlatformWithoutCoordinator) WatchAppearance(fn func()) {
	p.inner.WatchAppearance(fn)
}
func (p *barePlatformWithoutCoordinator) MarkRenderThreadAbandoned() {
	p.abandonedCalls.Add(1)
}

type threadedFakeWindow struct {
	*fakeRealWindow
	offThreadHistory  []bool
	requiresInline    bool
	recordCompleteLog bool
	mu                sync.Mutex
	completeLog       []bool
	holdReleaseCalls  atomic.Int32
	onHoldRelease     func()
	onSetOffThread    func(bool)
	onRequestFrame    func()
	onOccluded        func() bool
}

func (w *threadedFakeWindow) RequestFrame() {
	w.fakeRealWindow.RequestFrame()
	if w.onRequestFrame != nil {
		w.onRequestFrame()
	}
}

func (w *threadedFakeWindow) Occluded() bool {
	if w.onOccluded != nil {
		return w.onOccluded()
	}
	return w.occluded
}
func (w *threadedFakeWindow) BufferSize() (int, int) {
	w.bufSizeCalls++
	return w.bufW, w.bufH
}

var sharedThreadedPresFrame = &fakePresFrame{id: 1}

func (w *threadedFakeWindow) PreparePresent() platform.PresentationFrame {
	if w.preparePresentFn != nil {
		return w.preparePresentFn()
	}
	return sharedThreadedPresFrame
}
func (w *threadedFakeWindow) CompletePresent(frame platform.PresentationFrame, presented bool) {
	if w.recordCompleteLog {
		w.mu.Lock()
		w.completeLog = append(w.completeLog, presented)
		w.mu.Unlock()
	}
	if w.completePresentFn != nil {
		w.completePresentFn(frame, presented)
	}
}
func (w *threadedFakeWindow) HoldDestroy() func() {
	if w.holdDestroyNil {
		return nil
	}
	return func() {
		w.holdReleaseCalls.Add(1)
		if w.onHoldRelease != nil {
			w.onHoldRelease()
		}
	}
}
func (w *threadedFakeWindow) SetOffThreadSurface(active bool) {
	w.mu.Lock()
	w.offThreadHistory = append(w.offThreadHistory, active)
	cb := w.onSetOffThread
	w.mu.Unlock()
	if cb != nil {
		cb(active)
	}
}
func (w *threadedFakeWindow) RequiresInlinePresentation() bool {
	return w.requiresInline
}

type geometryThreadedFakeWindow struct {
	*threadedFakeWindow
	onState func()
}

var _ platform.GeometryWindow = (*geometryThreadedFakeWindow)(nil)

func (w *geometryThreadedFakeWindow) SetSize(width, height float32) {
	w.width = width
	w.height = height
}
func (w *geometryThreadedFakeWindow) NormalSize() (float32, float32) { return w.width, w.height }
func (w *geometryThreadedFakeWindow) State() platform.WindowState {
	if w.onState != nil {
		w.onState()
	}
	return platform.WindowStateNormal
}
func (w *geometryThreadedFakeWindow) SetMaximized(bool)  {}
func (w *geometryThreadedFakeWindow) SetFullScreen(bool) {}
func (w *geometryThreadedFakeWindow) Placement() string  { return "" }

type threadedFakeSurface struct {
	*fakeRenderSurface
	valMu          sync.Mutex
	nextValid      func() bool
	validCalls     int
	stallThreshold time.Duration
	acquireStalled bool
	callValidInCfg bool
	callValidInRnd bool
	onSetValid     func(fn func() bool)
}

func newThreadedFakeSurface(order *[]string) *threadedFakeSurface {
	return &threadedFakeSurface{
		fakeRenderSurface: &fakeRenderSurface{order: order},
		callValidInCfg:    true,
		callValidInRnd:    true,
	}
}

func (s *threadedFakeSurface) SetNextValidator(fn func() bool) {
	s.valMu.Lock()
	s.nextValid = fn
	cb := s.onSetValid
	s.valMu.Unlock()
	if cb != nil {
		cb(fn)
	}
}

func (s *threadedFakeSurface) SetAcquireStallThreshold(d time.Duration) {
	s.valMu.Lock()
	s.stallThreshold = d
	s.valMu.Unlock()
}

func (s *threadedFakeSurface) AcquireStalled() bool {
	s.valMu.Lock()
	defer s.valMu.Unlock()
	return s.acquireStalled
}

func (s *threadedFakeSurface) lastCfgSize() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastCfgW, s.lastCfgH
}

func (s *threadedFakeSurface) Configure(w, h int) error {
	s.valMu.Lock()
	v := s.nextValid
	s.nextValid = nil
	check := s.callValidInCfg
	s.valMu.Unlock()
	if check && v != nil {
		s.valMu.Lock()
		s.validCalls++
		s.valMu.Unlock()
		if !v() {
			return gpu.ErrRevoked
		}
	}
	return s.fakeRenderSurface.Configure(w, h)
}

func (s *threadedFakeSurface) Render(sc *scene.Scene, raster scene.GlyphRasterizer) error {
	s.valMu.Lock()
	v := s.nextValid
	s.nextValid = nil
	check := s.callValidInRnd
	s.valMu.Unlock()
	if check && v != nil {
		s.valMu.Lock()
		s.validCalls++
		s.valMu.Unlock()
		if !v() {
			return gpu.ErrRevoked
		}
	}
	return s.fakeRenderSurface.Render(sc, raster)
}

type threadedFakeGPUBackend struct {
	mu                 sync.Mutex
	order              *[]string
	newSurfErr         error
	newSurfCalls       int
	omitValidatorOnNth int
	surfaces           []*threadedFakeSurface
	bareSurfaces       []*fakeRenderSurface
	onNewSurface       func(seq int, s *threadedFakeSurface) error
	onRenderImage      func(sc *scene.Scene, raster scene.GlyphRasterizer) (*image.RGBA, error)
	onClose            func()
	closeCnt           int
	watchSetCnt        int
	devErr             error
	abandonedCnt       int
	abandonedOver      bool
	abandonedExh       bool
}

func (b *threadedFakeGPUBackend) newSurface(platform.SurfaceTarget) (renderSurface, error) {
	b.mu.Lock()
	b.newSurfCalls++
	seq := b.newSurfCalls
	err := b.newSurfErr
	omit := b.omitValidatorOnNth == seq
	hook := b.onNewSurface
	order := b.order
	b.mu.Unlock()

	if omit {
		bare := &fakeRenderSurface{order: order}
		b.mu.Lock()
		b.bareSurfaces = append(b.bareSurfaces, bare)
		b.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return bare, nil
	}
	s := newThreadedFakeSurface(order)
	if hook != nil {
		if herr := hook(seq, s); herr != nil {
			return nil, herr
		}
	}
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.surfaces = append(b.surfaces, s)
	b.mu.Unlock()
	return s, nil
}

func (b *threadedFakeGPUBackend) close() {
	b.mu.Lock()
	b.closeCnt++
	fn := b.onClose
	b.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (b *threadedFakeGPUBackend) renderImage(sc *scene.Scene, raster scene.GlyphRasterizer) (*image.RGBA, error) {
	b.mu.Lock()
	fn := b.onRenderImage
	b.mu.Unlock()
	if fn != nil {
		return fn(sc, raster)
	}
	return image.NewRGBA(image.Rect(0, 0, sc.Width, sc.Height)), nil
}

func (b *threadedFakeGPUBackend) setRenderWatch(*gpu.RenderWatch) {
	b.mu.Lock()
	b.watchSetCnt++
	b.mu.Unlock()
}

func (b *threadedFakeGPUBackend) adapterInfo() webgpu.AdapterInfo {
	return webgpu.AdapterInfo{Backend: webgpu.BackendMetal, Name: "TestGPU", Driver: "1.0"}
}

func (b *threadedFakeGPUBackend) presentMode() string { return "FIFO" }
func (b *threadedFakeGPUBackend) deviceError() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.devErr
}
func (b *threadedFakeGPUBackend) abandonedSurfaces() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.abandonedCnt
}
func (b *threadedFakeGPUBackend) abandonedOverflow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.abandonedOver
}
func (b *threadedFakeGPUBackend) abandonedExhausted() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.abandonedExh
}

func newThreadedTestWindow(plat *threadedFakePlatform, opts platform.WindowOptions, h platform.Handler) *threadedFakeWindow {
	return &threadedFakeWindow{
		fakeRealWindow: &fakeRealWindow{
			plat:   plat.fakeRealPlatform,
			opts:   opts,
			h:      h,
			width:  opts.Width,
			height: opts.Height,
			scale:  1,
		},
	}
}

// ---------------------------------------------------------------------------
// 1. Reenter, receipt ordering, safepoint补泵, Step A2 isolation & fatal guards
// ---------------------------------------------------------------------------

func TestThreadedRenderReceiptOrderingAndSkipStreak(t *testing.T) {
	plat := newThreadedFakePlatform()
	var wins []*threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw := newThreadedTestWindow(plat, opts, h)
		wins = append(wins, fw)
		return fw, nil
	}
	gpuBE := &threadedFakeGPUBackend{}

	app := NewApp()
	var gotErrors []error
	app.OnError(func(err error) {
		gotErrors = append(gotErrors, err)
	})

	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w1, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
		if werr != nil {
			return werr
		}
		w2, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
		if werr != nil {
			return werr
		}
		plat.drainUntil(t, time.Second, func() bool {
			return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
		})

		h := a.host.Load()
		// receiptSlotFreed must NEVER clear skipStreak, so consecutive ErrSkipped
		// stops scheduling wakes exactly after maxConsecutiveSkipWake (4).
		reqBefore := wins[0].requestFrameCnt
		for i := range maxConsecutiveSkipWake + 2 {
			gen := uint64(i + 1)
			w1.host.submittedGen = gen
			w1.host.frameRequested = false
			h.drainReceiptBatchPhaseA([]renderReceipt{
				{
					kind:        receiptFramePresented,
					wh:          w1.host,
					submitGen:   gen,
					surfaceGen:  w1.host.surfaceGen,
					deviceEpoch: h.currentDeviceEpoch(),
					presented:   false,
					err:         gpu.ErrSkipped,
				},
				{
					kind:        receiptSlotFreed,
					wh:          w1.host,
					surfaceGen:  w1.host.surfaceGen,
					deviceEpoch: h.currentDeviceEpoch(),
				},
			}, nil, false)
			h.drainPendingEffects()
		}
		if w1.host.skipStreak != maxConsecutiveSkipWake+2 {
			t.Fatalf("skipStreak = %d, want %d (receiptSlotFreed cleared skipStreak)", w1.host.skipStreak, maxConsecutiveSkipWake+2)
		}
		if gotWakes := wins[0].requestFrameCnt - reqBefore; gotWakes != maxConsecutiveSkipWake {
			t.Fatalf("consecutive ErrSkipped wakes = %d, want exact cap %d", gotWakes, maxConsecutiveSkipWake)
		}

		// Arrival-order skipStreak preservation: ErrSceneContent(g1) creates an error
		// barrier so Presented(g2) is deferred to pendingEffects, while Phase A immediately
		// zeros skipStreak on g2 and increments it on ErrSkipped(g3). When Phase B later
		// applies effectWindowVisual(g2), it must NOT clobber g3's skipStreak == 1.
		w1.host.skipStreak = 3
		w1.host.submittedGen = 103
		h.drainReceiptBatchPhaseA([]renderReceipt{
			{
				kind:        receiptFramePresented,
				wh:          w1.host,
				submitGen:   101,
				surfaceGen:  w1.host.surfaceGen,
				deviceEpoch: h.currentDeviceEpoch(),
				presented:   false,
				err:         gpu.ErrSceneContent,
			},
			{
				kind:           receiptFramePresented,
				wh:             w1.host,
				submitGen:      102,
				surfaceGen:     w1.host.surfaceGen,
				deviceEpoch:    h.currentDeviceEpoch(),
				presented:      true,
				acquireStalled: true,
			},
			{
				kind:        receiptFramePresented,
				wh:          w1.host,
				submitGen:   103,
				surfaceGen:  w1.host.surfaceGen,
				deviceEpoch: h.currentDeviceEpoch(),
				presented:   false,
				err:         gpu.ErrSkipped,
			},
		}, nil, false)
		if w1.host.pendingErrorBarrier != 1 || w1.host.skipStreak != 1 {
			t.Fatalf("after Phase A: barrier=%d skipStreak=%d, want 1/1", w1.host.pendingErrorBarrier, w1.host.skipStreak)
		}
		h.drainPendingEffects()
		if w1.host.pendingErrorBarrier != 0 || w1.host.skipStreak != 1 || w1.host.visualGen != 102 {
			t.Fatalf("after Phase B: barrier=%d skipStreak=%d visualGen=%d, want 0/1/102",
				w1.host.pendingErrorBarrier, w1.host.skipStreak, w1.host.visualGen)
		}
		if len(gotErrors) != 1 || !errors.Is(gotErrors[0], gpu.ErrSceneContent) {
			t.Fatalf("reported errors = %v, want [ErrSceneContent]", gotErrors)
		}

		// ErrOccluded resets skipStreak without requesting a wake.
		reqBeforeOcc := wins[0].requestFrameCnt
		h.drainReceiptBatchPhaseA([]renderReceipt{{
			kind:        receiptFramePresented,
			wh:          w1.host,
			submitGen:   104,
			surfaceGen:  w1.host.surfaceGen,
			deviceEpoch: h.currentDeviceEpoch(),
			presented:   false,
			err:         gpu.ErrOccluded,
		}}, nil, false)
		h.drainPendingEffects()
		if w1.host.skipStreak != 0 || wins[0].requestFrameCnt != reqBeforeOcc {
			t.Fatalf("ErrOccluded mismatch: skipStreak=%d wakes=%d", w1.host.skipStreak, wins[0].requestFrameCnt-reqBeforeOcc)
		}

		// Global fatalBarrier truncates sibling visual updates in the same batch.
		w2PresentedBefore := w2.host.presentedFrames
		h.drainReceiptBatchPhaseA([]renderReceipt{
			{
				kind:        receiptFramePresented,
				wh:          w1.host,
				submitGen:   105,
				surfaceGen:  w1.host.surfaceGen,
				deviceEpoch: h.currentDeviceEpoch(),
				presented:   false,
				err:         webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("fatal-batch")),
			},
			{
				kind:        receiptFramePresented,
				wh:          w2.host,
				submitGen:   1,
				surfaceGen:  w2.host.surfaceGen,
				deviceEpoch: h.currentDeviceEpoch(),
				presented:   true,
			},
		}, nil, false)
		if !h.fatalBarrier || w2.host.presentedFrames != w2PresentedBefore {
			t.Fatalf("fatalBarrier did not suppress sibling visual update: barrier=%v w2Presented=%d->%d",
				h.fatalBarrier, w2PresentedBefore, w2.host.presentedFrames)
		}
		h.drainPendingEffects()
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
}

func TestThreadedRenderSyncPostReentryAndSafepointDrain(t *testing.T) {
	plat := newThreadedFakePlatform()
	plat.syncPostOnUIThread = true
	var fw *threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = newThreadedTestWindow(plat, opts, h)
		return fw, nil
	}
	gpuBE := &threadedFakeGPUBackend{}

	app := NewApp()
	plat.uiApp = app

	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 100}, Div())
		if werr != nil {
			return werr
		}
		plat.drainUntil(t, time.Second, func() bool {
			return w.host.surfaceState == realSurfaceReady
		})
		h := a.host.Load()

		// 1) Sync Post while syncWaitDepth > 0 defers and flushes on endSyncWait().
		var postRan int
		h.beginSyncWait()
		a.Post(func() { postRan++ })
		if postRan != 0 {
			t.Fatalf("App.Post ran inside syncWaitDepth > 0: %d", postRan)
		}
		h.endSyncWait()
		if postRan != 1 {
			t.Fatalf("endSyncWait safepoint did not flush deferred App.Post: %d", postRan)
		}

		// 2) Sync Post inside a.Batch flushes at flushDirtyCursorsOnly() safepoint exit.
		var batchPostRan int
		a.Batch(func() {
			h.beginSyncWait()
			a.Post(func() { batchPostRan++ })
			h.endSyncWait() // Still inside Batch (batchDepth > 0), must NOT run yet.
			if batchPostRan != 0 {
				t.Fatalf("App.Post ran while Batch was still active: %d", batchPostRan)
			}
		})
		if batchPostRan != 1 {
			t.Fatalf("Batch exit (flushDirtyCursorsOnly) did not flush deferred App.Post: %d", batchPostRan)
		}

		// 3) Sync Post inside withGPUOp flushes at withGPUOp exit (including panic unwind).
		var gpuOpPostRan int
		_ = h.withGPUOp(func() error {
			h.beginSyncWait()
			a.Post(func() { gpuOpPostRan++ })
			h.endSyncWait()
			if gpuOpPostRan != 0 {
				t.Fatalf("App.Post ran inside withGPUOp: %d", gpuOpPostRan)
			}
			return nil
		})
		if gpuOpPostRan != 1 {
			t.Fatalf("withGPUOp exit did not flush deferred App.Post: %d", gpuOpPostRan)
		}

		var unwindPostRan int
		func() {
			defer func() { _ = recover() }()
			h.withGPUOpVoid(func() {
				h.beginSyncWait()
				a.Post(func() { unwindPostRan++ })
				h.endSyncWait()
				panic("synthetic-gpu-op-panic")
			})
		}()
		if unwindPostRan != 1 {
			t.Fatalf("withGPUOpVoid panic unwind did not flush deferred App.Post: %d", unwindPostRan)
		}

		// 4) Reentrant sync Post while drainUIPump is already draining keeps pumpDraining intact.
		var outerRan, innerRan int
		a.Post(func() {
			outerRan++
			if !h.isPumpDraining() {
				t.Fatal("pumpDraining must be true during outer drainUIPump callback")
			}
			a.Post(func() { innerRan++ })
			if !h.isPumpDraining() {
				t.Fatal("reentrant sync Post cleared outer pumpDraining")
			}
		})
		if outerRan != 1 || innerRan != 1 {
			t.Fatalf("reentrant sync Post did not drain both callbacks: outer=%d inner=%d", outerRan, innerRan)
		}
		_ = fw
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
}

func TestThreadedRenderPlatformCallbackReentrantCloseAndPanicIsolation(t *testing.T) {
	plat := newThreadedFakePlatform()
	var wins []*threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw := newThreadedTestWindow(plat, opts, h)
		wins = append(wins, fw)
		return fw, nil
	}
	gpuBE := &threadedFakeGPUBackend{}

	app := NewApp()
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w1, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 100}, Div())
		if werr != nil {
			return werr
		}
		w2, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 100}, Div())
		if werr != nil {
			return werr
		}
		plat.drainUntil(t, time.Second, func() bool {
			return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
		})

		h := a.host.Load()
		var release1Calls, release2Calls int
		wins[1].holdDestroyNil = true // Force stopWindowBounded -> drainReceipts(true) reentrancy!
		lease1 := &closeLease{
			hold: func() {
				release1Calls++
				// Reentrantly close w2 synchronously while outer platform callbacks are mid-batch.
				w2.Close()
			},
		}
		lease2 := &closeLease{
			hold: func() {
				release2Calls++
			},
		}
		h.drainReceiptBatchPhaseA([]renderReceipt{
			{kind: receiptWindowClosed, wh: w1.host, closeLease: lease1},
			{kind: receiptWindowClosed, wh: w1.host, closeLease: lease2},
		}, nil, false)
		if release1Calls != 1 || release2Calls != 1 || !w2.Closed() {
			t.Fatalf("platform callback reentrant close lost callbacks: r1=%d r2=%d w2Closed=%v", release1Calls, release2Calls, w2.Closed())
		}

		// Platform callback panic isolation: panic in first callback must still invoke second callback.
		var secondRan bool
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			h.drainReceiptBatchPhaseA([]renderReceipt{
				{kind: receiptWindowClosed, closeLease: &closeLease{hold: func() { panic("first-cb-panic") }}},
				{kind: receiptWindowClosed, closeLease: &closeLease{hold: func() { secondRan = true }}},
			}, nil, false)
		}()
		if recovered != "first-cb-panic" || !secondRan {
			t.Fatalf("platform callback panic isolation failed: recovered=%v secondRan=%v", recovered, secondRan)
		}

		// Step B panic continuation: panic in first effect leaves cursor advanced so next
		// drainPendingEffects resumes cleanly with remaining effects.
		var onErrorCount int
		app.OnError(func(error) {
			onErrorCount++
			if onErrorCount == 1 {
				panic("first-effect-panic")
			}
		})
		h.pendingEffects = append(h.pendingEffects,
			renderEffect{kind: effectWindowError, wh: w1.host, err: gpu.ErrSceneContent, surfaceGen: w1.host.surfaceGen, deviceEpoch: h.currentDeviceEpoch(), hasBarrier: true},
			renderEffect{kind: effectWindowVisual, visualKind: receiptFramePresented, wh: w1.host, submitGen: 77, surfaceGen: w1.host.surfaceGen, deviceEpoch: h.currentDeviceEpoch()},
		)
		w1.host.pendingErrorBarrier = 1
		var stepBPanic any
		func() {
			defer func() { stepBPanic = recover() }()
			h.drainPendingEffects()
		}()
		if stepBPanic != "first-effect-panic" || w1.host.pendingErrorBarrier != 0 {
			t.Fatalf("Step B barrier did not decrement atomically before panic: panic=%v barrier=%d", stepBPanic, w1.host.pendingErrorBarrier)
		}
		h.drainPendingEffects()
		if w1.host.visualGen != 77 {
			t.Fatalf("Step B did not resume remaining visual effect: visualGen=%d, want 77", w1.host.visualGen)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
}

func TestThreadedRenderTerminateSafepointAndWindowsDefer(t *testing.T) {
	plat := newThreadedFakePlatform()
	var fw *threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = newThreadedTestWindow(plat, opts, h)
		return fw, nil
	}
	gpuBE := &threadedFakeGPUBackend{}

	app := NewApp()
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 100}, Div())
		if werr != nil {
			return werr
		}
		plat.drainUntil(t, time.Second, func() bool {
			return w.host.surfaceState == realSurfaceReady
		})
		h := a.host.Load()

		// Windows threaded sync WndProc seam: Terminate at top-level idle MUST defer
		// to onPlatformShutdownHook with 0ms sync wait inside WndProc.
		h.testForceWindowsSyncWndProc = true
		plat.getAppHandler().Terminate()
		if h.stopPhaseValue() != hostTerminateDeferred || !a.isAlive() {
			t.Fatalf("Windows threaded Terminate did not defer: stopPhase=%v alive=%v", h.stopPhaseValue(), a.isAlive())
		}
		if plat.quitCalls.Load() < 1 {
			t.Fatalf("Windows threaded deferred Terminate did not call Quit: %d", plat.quitCalls.Load())
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
	if app.isAlive() || gpuBE.closeCnt != 1 || plat.flushDestroyCnt.Load() != 1 {
		t.Fatalf("post-Run shutdown incomplete: alive=%v gpuClose=%d flushDestroys=%d",
			app.isAlive(), gpuBE.closeCnt, plat.flushDestroyCnt.Load())
	}
}

// ---------------------------------------------------------------------------
// 2. Startup negotiation, close-while-creating matrix, screenshots & fallback
// ---------------------------------------------------------------------------

func TestThreadedRenderStartupNegotiationAndCapabilities(t *testing.T) {
	t.Run("missing_shutdown_safety_stays_inline", func(t *testing.T) {
		plat := newFakeRealPlatform() // Does NOT implement ShutdownSafety.
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		var threaded bool
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			threaded = a.host.Load().executor().isThreadedActive()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		if threaded {
			t.Fatal("threaded renderer activated despite platform lacking ShutdownSafety")
		}
	})

	t.Run("inline_requirement_stays_inline", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		plat.requiresInline = true
		gpuBE := &threadedFakeGPUBackend{}
		app := NewApp()
		var threaded bool
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			threaded = a.host.Load().executor().isThreadedActive()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		if threaded {
			t.Fatal("threaded renderer activated despite RequiresInlinePresentation() == true")
		}
	})

	t.Run("missing_shutdown_coordinator_stops_cleanly", func(t *testing.T) {
		inner := newFakeRealPlatform()
		inner.skipShutdownHook = true
		plat := &barePlatformWithoutCoordinator{inner: inner}
		gpuBE := &threadedFakeGPUBackend{}
		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			_, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			return werr
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode without ShutdownCoordinator: %v", err)
		}
		if app.isAlive() {
			t.Fatal("app remained alive after shutdown without ShutdownCoordinator")
		}
	})

	t.Run("second_window_missing_validator_fails_cleanly", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			return newThreadedTestWindow(plat, opts, h), nil
		}
		gpuBE := &threadedFakeGPUBackend{omitValidatorOnNth: 2}
		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady
			})
			_, werr = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return a.host.Load().isFatalClaimed()
			})
			return nil
		})
		if !errors.Is(err, errSurfaceMissingValidator) {
			t.Fatalf("runWithPlatformWithMode err = %v, want errSurfaceMissingValidator", err)
		}
		if len(gpuBE.bareSurfaces) != 1 || gpuBE.bareSurfaces[0].closeCnt != 1 {
			t.Fatalf("surface missing validator was not closed: bareSurfaces=%d", len(gpuBE.bareSurfaces))
		}
	})
}

func TestThreadedRenderCloseWhileSurfaceCreatingMatrix(t *testing.T) {
	t.Run("close_during_successful_newSurface_destroys_without_installing_or_fatal", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		enteredCreate := make(chan struct{})
		releaseCreate := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, _ *threadedFakeSurface) error {
				if seq == 2 {
					close(enteredCreate)
					<-releaseCreate
				}
				return nil
			},
		}
		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })

			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			<-enteredCreate
			// Close w2 while its UI wh.surface is nil and surfaceState == realSurfaceOpening.
			w2.Close()
			exec := requireThreadedExec(t, a.host.Load())
			if exec.pendingAsyncCloses() != 1 {
				t.Fatalf("asyncCloses = %d during opening close, want 1", exec.pendingAsyncCloses())
			}
			close(releaseCreate)
			plat.drainUntil(t, time.Second, func() bool {
				return exec.pendingAsyncCloses() == 0
			})
			if wins[1].holdReleaseCalls.Load() != 1 {
				t.Fatalf("HoldDestroy release calls = %d, want 1", wins[1].holdReleaseCalls.Load())
			}
			if a.host.Load().isFatalClaimed() || !w1.host.isOpen() {
				t.Fatalf("closing w2 while creating killed sibling w1: fatal=%v w1Open=%v",
					a.host.Load().isFatalClaimed(), w1.host.isOpen())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		if len(gpuBE.surfaces) != 2 || gpuBE.surfaces[1].closeCnt != 1 {
			t.Fatalf("surface created for closed window was not destroyed: len=%d closeCnt=%d",
				len(gpuBE.surfaces), gpuBE.surfaces[1].closeCnt)
		}
	})

	t.Run("close_during_failing_ensureBackend_does_not_emit_fatal", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var fw *threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = newThreadedTestWindow(plat, opts, h)
			fw.target.Kind = platform.SurfaceXlib
			return fw, nil
		}
		enteredOpen := make(chan struct{})
		releaseOpen := make(chan struct{})
		app := NewApp()
		app.SetQuitOnLastWindowClosed(false)
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) {
			close(enteredOpen)
			<-releaseOpen
			return nil, errors.New("backend open failed after close")
		}, renderExecThreaded, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			<-enteredOpen
			w.Close()
			close(releaseOpen)
			exec := requireThreadedExec(t, a.host.Load())
			plat.drainUntil(t, time.Second, func() bool {
				return exec.pendingAsyncCloses() == 0
			})
			if a.host.Load().isFatalClaimed() {
				t.Fatal("closing window during failing ensureBackend must not trigger fatal dialog")
			}
			if fw.holdReleaseCalls.Load() != 1 {
				t.Fatalf("HoldDestroy release calls = %d, want 1", fw.holdReleaseCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode returned unexpected error: %v", err)
		}
	})

	t.Run("x11_close_during_missing_validator_abandons_surface", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var fw *threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = newThreadedTestWindow(plat, opts, h)
			fw.target.Kind = platform.SurfaceXlib
			fw.holdDestroyNil = true // Simulate X11 DestroyNotify (releaseHold == nil -> closeAbandon == true)
			return fw, nil
		}
		entered := make(chan struct{})
		release := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			omitValidatorOnNth: 1,
		}
		openFactory := func() (gpuBackend, error) {
			return &gatedNewSurfaceBackend{
				inner: gpuBE,
				onCall: func() {
					close(entered)
					<-release
				},
			}, nil
		}
		app := NewApp()
		app.SetQuitOnLastWindowClosed(false)
		err := app.runWithPlatformWithMode(plat, openFactory, renderExecThreaded, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			<-entered
			var releaseOnce sync.Once
			plat.lastSignal().onWait = func() {
				releaseOnce.Do(func() {
					close(release)
				})
			}
			w.Close()
			if a.host.Load().isFatalClaimed() {
				t.Fatal("X11 close during missing validator triggered fatal dialog")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		if len(gpuBE.bareSurfaces) != 1 || gpuBE.bareSurfaces[0].abandonCnt != 1 || gpuBE.bareSurfaces[0].closeCnt != 0 {
			t.Fatalf("X11 closeAbandon mismatch: abandon=%d close=%d",
				gpuBE.bareSurfaces[0].abandonCnt, gpuBE.bareSurfaces[0].closeCnt)
		}
	})

	t.Run("opening_pending_frame_retired_when_newSurface_fails_and_slotless_close_settles", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var fw *threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = newThreadedTestWindow(plat, opts, h)
			fw.recordCompleteLog = true
			return fw, nil
		}
		entered := make(chan struct{})
		release := make(chan struct{})
		wantErr := errors.New("newSurface-failed-with-pending-frame")
		gpuBE := &threadedFakeGPUBackend{
			devErr: errors.New("synthetic-backend-fault"),
			onNewSurface: func(_ int, _ *threadedFakeSurface) error {
				close(entered)
				<-release
				return wantErr
			},
		}
		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			<-entered
			// Submit a frame while the slot is still slotStateCreating (realSurfaceOpening).
			fw.h.Frame(platform.FrameInfo{})
			close(release)
			plat.drainUntil(t, time.Second, func() bool {
				return a.host.Load().isFatalClaimed()
			})
			// Slot was deleted on create failure, and its pending frame must have retired with presented=false.
			fw.mu.Lock()
			gotLog := slices.Clone(fw.completeLog)
			fw.mu.Unlock()
			if len(gotLog) != 1 || gotLog[0] {
				t.Fatalf("pending frame on failed create did not retire with presented=false: %v", gotLog)
			}
			// Closing w now exercises the slotless cmdCloseWindow + single closeLease settlement.
			w.Close()
			return nil
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("runWithPlatformWithMode err = %v, want %v", err, wantErr)
		}
		if fw.holdReleaseCalls.Load() != 1 {
			t.Fatalf("slotless closeLease hold calls = %d, want 1", fw.holdReleaseCalls.Load())
		}
	})
}

type gatedNewSurfaceBackend struct {
	inner  *threadedFakeGPUBackend
	onCall func()
}

func (g *gatedNewSurfaceBackend) newSurface(target platform.SurfaceTarget) (renderSurface, error) {
	if g.onCall != nil {
		g.onCall()
	}
	return g.inner.newSurface(target)
}

func (g *gatedNewSurfaceBackend) close() { g.inner.close() }

func TestThreadedRenderScreenshotQuotaCancellationAndFallbackPreservation(t *testing.T) {
	t.Run("quota_cap_and_all_four_locations_canceled_before_fatal_dialog", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var fw *threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = newThreadedTestWindow(plat, opts, h)
			return fw, nil
		}
		inFlightEntered := make(chan struct{})
		inFlightRelease := make(chan struct{})
		var shotCall atomic.Int32
		gpuBE := &threadedFakeGPUBackend{
			onRenderImage: func(sc *scene.Scene, _ scene.GlyphRasterizer) (*image.RGBA, error) {
				if shotCall.Add(1) == 1 {
					close(inFlightEntered)
					<-inFlightRelease
				}
				return image.NewRGBA(image.Rect(0, 0, sc.Width, sc.Height)), nil
			},
		}

		var doneCount atomic.Int32
		var doneCountAtDialog int32
		plat.onShowFatal = func(_, _ string) {
			doneCountAtDialog = doneCount.Load()
			close(inFlightRelease)
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div().Style(NewStyle().Width(120).Height(80).Build()))
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })
			fw.h.Frame(platform.FrameInfo{})
			plat.drainUntil(t, time.Second, func() bool { return w.host.presentedFrames >= 1 })

			// Queue 4 screenshots (filling maxPendingScreenshots == 4); 5th and 6th fail immediately.
			for range maxPendingScreenshots {
				w.screenshotForAgent(false, func(_ *image.RGBA, aerr *corebridge.AgentError) {
					if aerr != nil {
						doneCount.Add(1)
					}
				})
			}
			var overflowErrs int
			for range 2 {
				w.screenshotForAgent(false, func(_ *image.RGBA, aerr *corebridge.AgentError) {
					if aerr != nil && aerr.Code == corebridge.AgentErrFailed {
						overflowErrs++
					}
				})
			}
			if overflowErrs != 2 {
				t.Fatalf("overflow screenshots rejected = %d, want 2", overflowErrs)
			}

			// Wait until shot #1 is actively executing on the render thread while shots #2..#4 remain queued.
			<-inFlightEntered

			// Also place one completed screenshot effect into pendingEffects to cover all 4 sites.
			h := a.host.Load()
			var effectShotCanceled atomic.Bool
			h.pendingEffects = append(h.pendingEffects, renderEffect{
				kind: effectScreenshotDone,
				ticket: &pendingScreenshot{
					done: func(_ *image.RGBA, aerr *corebridge.AgentError) {
						if aerr != nil {
							effectShotCanceled.Store(true)
						}
					},
				},
			})

			// Trigger fatal commit: all 4 pendingShots + pendingEffects screenshot must be
			// canceled BEFORE ShowFatalMessage while keeping inFlightShot's scene slot pinned.
			h.commitFatalEffect(renderEffect{
				kind: effectFatalGPUError,
				wh:   w.host,
				err:  webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("fatal-with-shots")),
			})
			if !effectShotCanceled.Load() {
				t.Fatal("pendingEffects screenshot was not canceled before ShowFatalMessage")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		if doneCountAtDialog != maxPendingScreenshots {
			t.Fatalf("canceled pending screenshots before ShowFatalMessage = %d, want %d", doneCountAtDialog, maxPendingScreenshots)
		}
	})

	t.Run("fallback_to_inline_preserves_completed_screenshot_pixels", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 1 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		shotDone := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onRenderImage: func(sc *scene.Scene, _ scene.GlyphRasterizer) (*image.RGBA, error) {
				img := image.NewRGBA(image.Rect(0, 0, sc.Width, sc.Height))
				img.Pix[0] = 0xAB
				close(shotDone)
				return img, nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div().Style(NewStyle().Width(100).Height(60).Build()))
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			wins[0].h.Frame(platform.FrameInfo{})
			plat.drainUntil(t, time.Second, func() bool { return w1.host.presentedFrames >= 1 })

			exec := requireThreadedExec(t, a.host.Load())
			exec.wakeSig.Reset()

			var gotImg *image.RGBA
			var gotErr *corebridge.AgentError
			w1.screenshotForAgent(false, func(img *image.RGBA, aerr *corebridge.AgentError) {
				gotImg = img
				gotErr = aerr
			})
			select {
			case <-shotDone:
			case <-time.After(time.Second):
				t.Fatal("timed out waiting for render thread to produce screenshot image")
			}
			// Wait deterministically on wakeSig (signaled immediately after receiptScreenshotDone
			// is appended to exec.receipts) without draining UI posts yet, then open w2 to
			// trigger fallbackToInline().
			if !exec.wakeSig.WaitOnUIThread(time.Second) {
				t.Fatal("timed out waiting for screenshot receipt signal")
			}
			exec.mu.Lock()
			hasRec := len(exec.receipts) > 0
			exec.mu.Unlock()
			if !hasRec {
				t.Fatal("expected undrained screenshot receipt in exec.receipts before fallbackToInline")
			}

			w2, werr := a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div())
			if werr != nil {
				return werr
			}
			if a.host.Load().executor().isThreadedActive() {
				t.Fatal("fallbackToInline did not switch executor to inline")
			}
			plat.drainUntil(t, time.Second, func() bool {
				return gotImg != nil || gotErr != nil
			})
			if gotErr != nil || gotImg == nil || gotImg.Pix[0] != 0xAB {
				t.Fatalf("fallbackToInline lost completed screenshot pixels: img=%v err=%+v", gotImg, gotErr)
			}
			// Stale visual effect from old threaded epoch must be rejected by surfaceGen + deviceEpoch.
			h := a.host.Load()
			h.pendingEffects = append(h.pendingEffects, renderEffect{
				kind:        effectWindowVisual,
				visualKind:  receiptSurfaceReady,
				wh:          w1.host,
				surfaceGen:  w1.host.surfaceGen - 1,
				deviceEpoch: h.currentDeviceEpoch() - 1,
			})
			h.drainPendingEffects()
			if w1.host.surfaceState != realSurfaceNone {
				t.Fatalf("stale visual effect mutated post-fallback surfaceState to %d", w1.host.surfaceState)
			}
			// Next frame on w1 lazily recreates inline surface and presents cleanly.
			wins[0].h.Frame(platform.FrameInfo{})
			if w1.host.surface == nil || w1.host.surfaceState != realSurfaceReady || w1.host.presentedFrames < 2 {
				t.Fatalf("post-fallback inline frame failed on w1: surf=%v state=%d presented=%d",
					w1.host.surface, w1.host.surfaceState, w1.host.presentedFrames)
			}
			_ = w2
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// 3. Timeouts, normal-stop retirement, NativeSignal symmetric close & lifecycle
// ---------------------------------------------------------------------------

func TestThreadedRenderTimeoutAbandonmentMatrix(t *testing.T) {
	t.Run("stopWindowBounded_timeout_abandons_all_surfaces_and_recovers_inline", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		var oldExec *threadedRenderExecutor
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			oldExec = requireThreadedExec(t, a.host.Load())
			oldExec.stopWindowTimeout = 15 * time.Millisecond

			// Block render thread on w1's frame.
			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered

			// Force sync stopWindowBounded on w1 (holdDestroyNil == true) -> times out and orphans oldExec.
			wins[0].holdDestroyNil = true
			w1.Close()

			if plat.abandonedCalls.Load() < 1 {
				t.Fatalf("MarkRenderThreadAbandoned not called on timeout: %d", plat.abandonedCalls.Load())
			}
			if a.host.Load().executor().isThreadedActive() {
				t.Fatal("host did not switch back to inline after stopWindowBounded timeout")
			}
			if w2.host.surfaceState != realSurfaceOrphaned {
				t.Fatalf("sibling w2 surfaceState = %d, want realSurfaceOrphaned", w2.host.surfaceState)
			}
			if gpuBE.surfaces[0].abandonCnt != 1 || gpuBE.surfaces[1].abandonCnt != 1 {
				t.Fatalf("tracked surfaces not abandoned on timeout: s0=%d s1=%d",
					gpuBE.surfaces[0].abandonCnt, gpuBE.surfaces[1].abandonCnt)
			}
			// Detached abandoned executor must release queued commands and unstarted pending submissions/leases.
			oldExec.mu.Lock()
			cmdsLeft := len(oldExec.cmds)
			pendingLeaked := false
			for _, slot := range oldExec.slots {
				if slot != nil && (slot.hasPending || slot.pending.sc != nil || slot.closeLease != nil) {
					pendingLeaked = true
				}
			}
			oldExec.mu.Unlock()
			if cmdsLeft != 0 || pendingLeaked {
				t.Fatalf("detachAbandonedExecutor retained stale references: cmds=%d pendingLeaked=%v", cmdsLeft, pendingLeaked)
			}

			// New window w3 opens cleanly in healthy inline mode.
			w3, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			wins[2].h.Frame(platform.FrameInfo{})
			if w3.host.presentedFrames != 1 {
				t.Fatalf("post-timeout inline w3 presentedFrames = %d, want 1", w3.host.presentedFrames)
			}

			// Unblock stuck render thread and confirm it exits promptly (rtStopping was set).
			close(renderRelease)
			select {
			case <-oldExec.done:
			case <-time.After(time.Second):
				t.Fatal("abandoned render thread did not exit promptly after driver unblocked")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		if plat.flushDestroyCnt.Load() != 0 {
			t.Fatalf("FlushPendingDestroys must NOT run when an executor was abandoned: %d", plat.flushDestroyCnt.Load())
		}
		if oldExec.lastSignalCloseCount() != 1 {
			t.Fatalf("symmetric NativeSignal close count = %d, want 1", oldExec.lastSignalCloseCount())
		}
	})

	t.Run("shutdownSync_timeout_skips_flush_and_font_close_until_thread_exits", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var fw *threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = newThreadedTestWindow(plat, opts, h)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(_ int, s *threadedFakeSurface) error {
				s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
					select {
					case <-renderEntered:
					default:
						close(renderEntered)
					}
					<-renderRelease
					return nil
				}
				return nil
			},
		}

		app := NewApp()
		var oldExec *threadedRenderExecutor
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })
			oldExec = requireThreadedExec(t, a.host.Load())
			oldExec.shutdownTimeout = 15 * time.Millisecond
			fw.h.Frame(platform.FrameInfo{})
			<-renderEntered
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		if plat.abandonedCalls.Load() < 1 || plat.flushDestroyCnt.Load() != 0 {
			t.Fatalf("shutdown timeout policy mismatch: abandoned=%d flushDestroys=%d",
				plat.abandonedCalls.Load(), plat.flushDestroyCnt.Load())
		}
		if app.fonts.sys == nil {
			t.Fatal("fonts were closed while abandoned render thread was still running")
		}
		close(renderRelease)
		select {
		case <-oldExec.done:
		case <-time.After(time.Second):
			t.Fatal("abandoned render thread did not exit after release")
		}
		if !oldExec.isShutdownStopped() {
			t.Fatal("oldExec did not reach rtStopped after thread exit")
		}
	})

	t.Run("fallback_timeout_orphans_executor_and_aborted_open_checks_openingAborted", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 1 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		var oldExec *threadedRenderExecutor
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			oldExec = requireThreadedExec(t, a.host.Load())
			oldExec.fallbackTimeout = 15 * time.Millisecond

			// Block w1 on render thread; then open w2 requiring inline presentation while
			// simulating w2 closing synchronously inside wait during fallbackToInline.
			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered
			sig := plat.lastSignal()
			var closeOnce sync.Once
			sig.onWait = func() {
				closeOnce.Do(func() {
					if len(wins) >= 2 {
						wins[1].Close()
					}
				})
			}
			_, werr = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if !errors.Is(werr, errWindowClosedDuringOpen) {
				t.Fatalf("aborted open after fallbackToInline err = %v, want errWindowClosedDuringOpen", werr)
			}
			if plat.abandonedCalls.Load() < 1 || w1.host.surfaceState != realSurfaceOrphaned {
				t.Fatalf("fallbackToInline timeout did not orphan oldExec: abandoned=%d w1State=%d",
					plat.abandonedCalls.Load(), w1.host.surfaceState)
			}
			close(renderRelease)
			select {
			case <-oldExec.done:
			case <-time.After(time.Second):
				t.Fatal("fallback-abandoned render thread did not exit")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		if oldExec.lastSignalCloseCount() != 1 {
			t.Fatalf("fallback-abandoned signal close count = %d, want 1", oldExec.lastSignalCloseCount())
		}
	})
}

func (exec *threadedRenderExecutor) lastSignalCloseCount() int32 {
	if s, ok := exec.wakeSig.(*spyNativeSignal); ok {
		return s.closeCalls.Load()
	}
	return 0
}

func TestThreadedRenderNormalStopRetiresPendingAndPreservesPresented(t *testing.T) {
	plat := newThreadedFakePlatform()
	var wins []*threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw := newThreadedTestWindow(plat, opts, h)
		fw.recordCompleteLog = true
		if len(wins) == 1 {
			fw.requiresInline = true
		}
		wins = append(wins, fw)
		return fw, nil
	}

	firstRenderEntered := make(chan struct{})
	firstRenderRelease := make(chan struct{})
	gpuBE := &threadedFakeGPUBackend{
		onNewSurface: func(seq int, s *threadedFakeSurface) error {
			if seq == 1 {
				var count atomic.Int32
				s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
					if count.Add(1) == 1 {
						close(firstRenderEntered)
						<-firstRenderRelease
					}
					return nil
				}
			}
			return nil
		},
	}

	app := NewApp()
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
		if werr != nil {
			return werr
		}
		plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })

		// Frame 1 enters in-flight on the render thread and blocks.
		wins[0].h.Frame(platform.FrameInfo{})
		<-firstRenderEntered

		// Frame 2 is queued in slot.pending while Frame 1 is in-flight.
		w1.host.presentDirty |= presentDirtyFrame
		wins[0].h.Frame(platform.FrameInfo{})

		// Trigger fallbackToInline normal stop while Frame 1 is finishing and Frame 2 is pending.
		var releaseOnce sync.Once
		plat.lastSignal().onWait = func() {
			releaseOnce.Do(func() {
				close(firstRenderRelease)
			})
		}
		oldExec := requireThreadedExec(t, a.host.Load())
		_, werr = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
		if werr != nil {
			return werr
		}

		// Verify Frame 1 got CompletePresent(true) and pending Frame 2 got CompletePresent(false)
		// via retireSlotPendingLocked + terminal drainTerminalPhaseA.
		wins[0].mu.Lock()
		logCopy := slices.Clone(wins[0].completeLog)
		wins[0].mu.Unlock()
		if !slices.Contains(logCopy, true) || !slices.Contains(logCopy, false) {
			t.Fatalf("expected both CompletePresent(true) and CompletePresent(false), got %v", logCopy)
		}
		oldExec.mu.Lock()
		remSlots, remCmds, remRecs, remShots := len(oldExec.slots), len(oldExec.cmds), len(oldExec.receipts), len(oldExec.pendingShots)
		oldExec.mu.Unlock()
		if remSlots != 0 || remCmds != 0 || remRecs != 0 || remShots != 0 || oldExec.pendingAsyncCloses() != 0 {
			t.Fatalf("finalizeStopped left dirty executor state: slots=%d cmds=%d recs=%d shots=%d closes=%d",
				remSlots, remCmds, remRecs, remShots, oldExec.pendingAsyncCloses())
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
}

func TestThreadedRenderNativeSignalLazyCreateAndSymmetricClose(t *testing.T) {
	t.Run("idle_executor_never_creates_signal_and_shuts_down_immediately", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		gpuBE := &threadedFakeGPUBackend{}
		app := NewApp()
		wantErr := errors.New("setup-failed-before-window")
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(*App) error {
			return wantErr
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("runWithPlatformWithMode err = %v, want %v", err, wantErr)
		}
		if plat.newSignalCnt.Load() != 0 {
			t.Fatalf("rtIdle executor created %d NativeSignal(s), want 0", plat.newSignalCnt.Load())
		}
	})

	t.Run("sync_resize_timeout_does_not_abandon_signal", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var fw *threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = newThreadedTestWindow(plat, opts, h)
			return fw, nil
		}
		entered := make(chan struct{})
		release := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(_ int, s *threadedFakeSurface) error {
				var c atomic.Int32
				s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
					if c.Add(1) == 1 {
						close(entered)
						<-release
					}
					return nil
				}
				return nil
			},
		}
		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })
			// SyncResize with tiny 5ms interval times out once while render is blocked.
			fw.h.Frame(platform.FrameInfo{Interval: 5 * time.Millisecond, SyncResize: true})
			sig := plat.lastSignal()
			if sig == nil || sig.closeCalls.Load() != 0 {
				t.Fatalf("ordinary waitSyncResize timeout closed NativeSignal prematurely: sig=%v", sig)
			}
			exec := requireThreadedExec(t, a.host.Load())
			exec.mu.Lock()
			abandoned := exec.uiWaitAbandoned
			exec.mu.Unlock()
			if abandoned {
				t.Fatal("ordinary waitSyncResize timeout must NOT set uiWaitAbandoned")
			}
			close(release)
			plat.drainUntil(t, time.Second, func() bool { return w.host.presentedFrames >= 1 })
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		if sig := plat.lastSignal(); sig == nil || sig.closeCalls.Load() != 1 {
			t.Fatalf("NativeSignal close count after normal shutdown = %v, want 1", sig)
		}
	})
}

func TestThreadedRenderPendingReplacementPromoteSyncResizeAndResizeValidation(t *testing.T) {
	plat := newThreadedFakePlatform()
	var fw *threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = newThreadedTestWindow(plat, opts, h)
		fw.recordCompleteLog = true
		return fw, nil
	}
	renderEntered := make(chan struct{})
	renderRelease := make(chan struct{})
	var renderCalls atomic.Int32
	gpuBE := &threadedFakeGPUBackend{
		onNewSurface: func(_ int, s *threadedFakeSurface) error {
			s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
				if renderCalls.Add(1) == 1 {
					close(renderEntered)
					<-renderRelease
				}
				return nil
			}
			return nil
		},
	}

	app := NewApp()
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 100}, Div().Style(NewStyle().Width(160).Height(100).Build()))
		if werr != nil {
			return werr
		}
		plat.drainUntil(t, time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })

		// PreparePresent() == nil must keep presentDirty and skip submission.
		fw.preparePresentFn = func() platform.PresentationFrame { return nil }
		w.host.presentDirty = presentDirtyFrame
		fw.h.Frame(platform.FrameInfo{})
		if w.host.presentDirty&presentDirtyFrame == 0 || w.host.submittedGen != 0 {
			t.Fatalf("PreparePresent()==nil mutated state: dirty=%d submittedGen=%d", w.host.presentDirty, w.host.submittedGen)
		}
		fw.preparePresentFn = nil

		// Frame 1 enters in-flight and blocks.
		fw.h.Frame(platform.FrameInfo{})
		<-renderEntered

		// Overwrite slot.pending 10 consecutive times while Frame 1 is in-flight:
		// settleReplacedSubmission must unpin + CompletePresent(false) immediately and keep pool <= 4 slots.
		// Also verify replacing a SyncResize pending frame with a non-SyncResize frame inherits syncResize.
		w.host.presentDirty |= presentDirtyFrame
		fw.h.Frame(platform.FrameInfo{Interval: time.Nanosecond, SyncResize: true})
		for range 10 {
			w.host.presentDirty |= presentDirtyFrame
			fw.h.Frame(platform.FrameInfo{})
		}
		exec := requireThreadedExec(t, a.host.Load())
		exec.mu.Lock()
		inheritedSyncResize := exec.slots[w.host] != nil && exec.slots[w.host].hasPending && exec.slots[w.host].pending.syncResize
		exec.mu.Unlock()
		if !inheritedSyncResize {
			t.Fatal("replacing a SyncResize pending submission lost syncResize priority")
		}
		if len(w.pipeline.render.extraSlots) != 0 {
			t.Fatalf("replacing pending 10 times expanded extraSlots to %d, want 0", len(w.pipeline.render.extraSlots))
		}

		// SyncResize with presentDirty == 0 while Frame 1 + pending frame are active hits promoteSyncResize!
		var releaseOnce sync.Once
		plat.lastSignal().onWait = func() {
			releaseOnce.Do(func() {
				close(renderRelease)
			})
		}
		fw.h.Frame(platform.FrameInfo{Interval: 500 * time.Millisecond, SyncResize: true})
		if w.host.lastAckedGen < w.host.submittedGen {
			t.Fatalf("promoteSyncResize did not wait for submittedGen: ack=%d sub=%d", w.host.lastAckedGen, w.host.submittedGen)
		}

		// Resized updates expectedW/expectedH on the slot via updateWindowSize and presents at new size.
		fw.width, fw.height, fw.scale = 240, 150, 2
		fw.h.Resized(240, 150, 2)
		fw.h.Frame(platform.FrameInfo{})
		plat.drainUntil(t, time.Second, func() bool {
			cw, ch := gpuBE.surfaces[0].lastCfgSize()
			return cw == 480 && ch == 300 && w.host.lastAckedGen >= w.host.submittedGen
		})
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
}

func TestThreadedRenderHideActivateResetDeviceAndDoubleValidator(t *testing.T) {
	plat := newThreadedFakePlatform()
	var wins []*threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw := newThreadedTestWindow(plat, opts, h)
		wins = append(wins, fw)
		return fw, nil
	}
	gpuBE := &threadedFakeGPUBackend{}

	app := NewApp()
	app.SetQuitOnLastWindowClosed(false)
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
		if werr != nil {
			return werr
		}
		plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })

		// Double validator check: revoke window inside Configure so the second validator
		// before Render rejects the frame with gpu.ErrRevoked.
		exec := requireThreadedExec(t, a.host.Load())
		cfgEntered := make(chan struct{})
		cfgRelease := make(chan struct{})
		gpuBE.surfaces[0].onConfigure = func(int, int) error {
			close(cfgEntered)
			<-cfgRelease
			return nil
		}
		wins[0].h.Frame(platform.FrameInfo{})
		<-cfgEntered
		w1.Hide() // Goes through editable_ime.go -> revokeWindow.
		close(cfgRelease)
		plat.drainUntil(t, time.Second, func() bool {
			return w1.host.lastAckedGen >= w1.host.submittedGen
		})
		if w1.host.presentedFrames != 0 {
			t.Fatalf("revoked frame after Configure still presented: %d", w1.host.presentedFrames)
		}
		gpuBE.surfaces[0].onConfigure = nil

		// Activate restores permission and presents cleanly.
		w1.Activate()
		wins[0].h.VisibilityChanged(true)
		wins[0].h.Frame(platform.FrameInfo{})
		plat.drainUntil(t, time.Second, func() bool { return w1.host.presentedFrames >= 1 })

		// Close last window (quitOnLast == false) triggers cmdResetDevice{epoch};
		// opening a new window re-creates GPU backend, re-attaches RenderWatch, and keeps rasterizer alive.
		w1.Close()
		plat.drainUntil(t, time.Second, func() bool { return exec.pendingAsyncCloses() == 0 })
		w2, werr := a.OpenWindow(WindowOptions{Width: 140, Height: 90}, Div())
		if werr != nil {
			return werr
		}
		plat.drainUntil(t, time.Second, func() bool { return w2.host.surfaceState == realSurfaceReady })
		wins[1].h.Frame(platform.FrameInfo{})
		plat.drainUntil(t, time.Second, func() bool { return w2.host.presentedFrames >= 1 })
		if gpuBE.watchSetCnt < 2 || exec.raster == nil {
			t.Fatalf("zero-window cmdResetDevice did not rebind watch or preserved raster: watchSet=%d raster=%v",
				gpuBE.watchSetCnt, exec.raster != nil)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 4 & 6. Oracle equivalence, abandoned pool limit, animOnly & priority scheduling
// ---------------------------------------------------------------------------

func TestThreadedRenderAbandonedPoolLimitReporting(t *testing.T) {
	plat := newThreadedFakePlatform()
	var fw *threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = newThreadedTestWindow(plat, opts, h)
		return fw, nil
	}
	gpuBE := &threadedFakeGPUBackend{}

	var errCount int
	var lastErr error
	app := NewApp()
	app.OnError(func(err error) {
		errCount++
		lastErr = err
	})
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
		if werr != nil {
			return werr
		}
		plat.drainUntil(t, time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })

		// Exhaust abandoned scene slots so runFrameBody hits handleAbandonedLimitReached
		// while txDepth == 1 && syncWaitDepth == 0 (deferred via pendingEffects to safepoint).
		for w.pipeline.render.abandonedCount < maxAbandonedSceneSlots {
			_ = w.pipeline.render.workBuffer()
			w.pipeline.render.swap()
			idx, _ := w.pipeline.render.pinPresented()
			w.pipeline.render.markSlotAbandoned(idx)
		}
		w.host.presentDirty |= presentDirtyFrame
		fw.h.Frame(platform.FrameInfo{})
		plat.drainUntil(t, time.Second, func() bool { return errCount == 1 })
		if !errors.Is(lastErr, errWindowScenePoolExhausted) || w.host.surfaceState != realSurfaceOrphaned {
			t.Fatalf("pool exhaustion report mismatch: err=%v state=%d", lastErr, w.host.surfaceState)
		}

		// Subsequent frames must not spam OnError.
		w.host.presentDirty |= presentDirtyFrame
		fw.h.Frame(platform.FrameInfo{})
		plat.drainPosts()
		if errCount != 1 {
			t.Fatalf("pool exhaustion spammed OnError: count=%d", errCount)
		}

		// Direct safepoint reporting branch on a second window.
		w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
		if werr != nil {
			return werr
		}
		w2.host.handleAbandonedLimitReached()
		if errCount != 2 || w2.host.surfaceState != realSurfaceOrphaned {
			t.Fatalf("direct safepoint pool exhaustion report failed: count=%d state=%d", errCount, w2.host.surfaceState)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
}

func TestThreadedRenderPrioritySchedulingAndFrameClock(t *testing.T) {
	t0 := time.Unix(1000, 0)
	mk := func(syncResize bool, skipped int, target time.Time, rr uint64) *renderWindowSlot {
		return &renderWindowSlot{
			skippedRounds: skipped,
			rrOrder:       rr,
			pending: renderSubmission{
				syncResize: syncResize,
				target:     target,
			},
		}
	}

	// 1) SyncResize beats starved and earliest target.
	if !betterRenderCandidate(mk(true, 0, time.Time{}, 99), mk(false, 5, t0, 1)) {
		t.Fatal("SyncResize must outrank starved and predicted target")
	}
	// 2) Starved (>= 2) beats non-starved with earlier target; higher skippedRounds wins tie.
	if !betterRenderCandidate(mk(false, 2, t0.Add(time.Second), 50), mk(false, 1, t0, 1)) {
		t.Fatal("starved >= 2 must outrank non-starved")
	}
	if !betterRenderCandidate(mk(false, 4, t0.Add(time.Second), 50), mk(false, 2, t0, 1)) {
		t.Fatal("higher skippedRounds must win among starved candidates")
	}
	// 3) Valid non-zero target beats zero unpredicted target; earlier target beats later.
	if !betterRenderCandidate(mk(false, 0, t0.Add(time.Second), 50), mk(false, 0, time.Time{}, 1)) {
		t.Fatal("predicted target must outrank unpredicted zero target")
	}
	if !betterRenderCandidate(mk(false, 0, t0, 50), mk(false, 0, t0.Add(16*time.Millisecond), 1)) {
		t.Fatal("earlier target must outrank later target")
	}
	// 4) Round-robin tie-breaker.
	if !betterRenderCandidate(mk(false, 0, time.Time{}, 1), mk(false, 0, time.Time{}, 2)) {
		t.Fatal("lower rrOrder must win tie-breaker")
	}

	// FrameInfo clock rules: ResetPrediction clears old target while preserving known Interval.
	wh := &realWindowHost{}
	wh.updateFrameClock(platform.FrameInfo{Target: t0, Interval: 8 * time.Millisecond})
	if wh.displayInterval != 8*time.Millisecond || !wh.lastFrameTarget.Equal(t0) {
		t.Fatalf("initial frame clock = (%v, %v)", wh.displayInterval, wh.lastFrameTarget)
	}
	wh.updateFrameClock(platform.FrameInfo{ResetPrediction: true})
	if wh.displayInterval != 8*time.Millisecond || !wh.lastFrameTarget.IsZero() {
		t.Fatalf("ResetPrediction failed: interval=%v target=%v", wh.displayInterval, wh.lastFrameTarget)
	}
	h := &realWindowHandler{host: wh}
	h.Presented(platform.PresentationFeedback{RefreshInterval: 16 * time.Millisecond})
	if wh.displayInterval != 16*time.Millisecond {
		t.Fatalf("Presented feedback did not update displayInterval: %v", wh.displayInterval)
	}
}

func TestThreadedRenderAnimOnlyBackpressureAndOracleEquivalence(t *testing.T) {
	plat := newThreadedFakePlatform()
	var fw *threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = newThreadedTestWindow(plat, opts, h)
		return fw, nil
	}
	renderEntered := make(chan struct{})
	renderRelease := make(chan struct{})
	var renderCalls atomic.Int32
	gpuBE := &threadedFakeGPUBackend{
		onNewSurface: func(_ int, s *threadedFakeSurface) error {
			s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
				if renderCalls.Add(1) == 1 {
					close(renderEntered)
					<-renderRelease
				}
				return nil
			}
			return nil
		},
	}

	app := NewApp()
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 100}, Div().Style(NewStyle().Width(160).Height(100).Build()))
		if werr != nil {
			return werr
		}
		w.pipeline.verifyIncremental = true
		plat.drainUntil(t, time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })

		checkVerify := func(step string) {
			t.Helper()
			if err := w.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("incremental oracle mismatch at %s: %v", step, err)
			}
		}

		// Frame 1 enters render thread and blocks.
		fw.h.Frame(platform.FrameInfo{})
		<-renderEntered
		checkVerify("frame 1")

		// Frame 2 occupies slot.pending.
		w.host.presentDirty |= presentDirtyFrame
		fw.h.Frame(platform.FrameInfo{})
		checkVerify("frame 2")

		// Simulate pure animation-frame tick while slot.pending is full.
		w.pipeline.tree.anim.active = true
		reqBefore := fw.requestFrameCnt
		paintsBefore := w.pipeline.counters.Paints
		fw.h.Frame(platform.FrameInfo{})
		checkVerify("anim backpressured tick")
		if !w.host.animBackpressured {
			t.Fatal("animOnly frame with full pending slot did not enter animBackpressured")
		}
		if w.pipeline.counters.Paints != paintsBefore {
			t.Fatal("animOnly backpressured frame ran paint unnecessarily")
		}
		if fw.requestFrameCnt != reqBefore {
			t.Fatalf("finishFrameTx requested VSync while animBackpressured: %d -> %d", reqBefore, fw.requestFrameCnt)
		}

		// Release Frame 1 so Frame 2 is claimed and receiptSlotFreed lifts backpressure.
		close(renderRelease)
		plat.drainUntil(t, time.Second, func() bool { return !w.host.animBackpressured })
		if fw.requestFrameCnt <= reqBefore {
			t.Fatal("receiptSlotFreed did not wake animation after lifting backpressure")
		}
		// Run a follow-up dirty frame after backpressure lifts and verify oracle equivalence remains clean.
		w.host.presentDirty |= presentDirtyFrame
		fw.h.Frame(platform.FrameInfo{})
		checkVerify("post-backpressure frame")
		plat.drainUntil(t, time.Second, func() bool { return w.host.presentedFrames >= 3 })
		checkVerify("post-backpressure settled")
		w.pipeline.tree.anim.active = false
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
}

func TestThreadedRenderCloseDuringStoppingWaitsForSurfaceDestroy(t *testing.T) {
	t.Run("with_deferred_destroy_hold", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		var seqCounter atomic.Int32
		var renderDoneOrder, surfCloseOrder, holdReleaseOrder atomic.Int32
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 1 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						close(renderEntered)
						<-renderRelease
						renderDoneOrder.Store(seqCounter.Add(1))
						return nil
					}
					s.onClose = func() {
						surfCloseOrder.Store(seqCounter.Add(1))
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			// Override HoldDestroy tracking via a wrapper on w1's window host release order.
			origWin := wins[0]
			w1.plat = &holdOrderWindow{
				threadedFakeWindow: origWin,
				onHoldRelease: func() {
					holdReleaseOrder.Store(seqCounter.Add(1))
				},
			}

			origWin.h.Frame(platform.FrameInfo{})
			<-renderEntered

			// During fallbackToInline -> shutdown(rtStopping), reentrantly close w1 with HoldDestroy.
			var once sync.Once
			plat.lastSignal().onWait = func() {
				once.Do(func() {
					w1.Close()
					if holdReleaseOrder.Load() != 0 {
						t.Error("HoldDestroy released prematurely while render thread was still in-flight under rtStopping")
					}
					close(renderRelease)
				})
			}
			_, werr = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		r, c, h := renderDoneOrder.Load(), surfCloseOrder.Load(), holdReleaseOrder.Load()
		if r == 0 || c == 0 || h == 0 || !(r < c && c < h) {
			t.Fatalf("expected render(%d) < surf.Close(%d) < holdRelease(%d)", r, c, h)
		}
	})

	t.Run("without_deferred_destroy_hold", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		var seqCounter atomic.Int32
		var renderDoneOrder, surfCloseOrder, offThreadFalseOrder atomic.Int32
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 0 {
				fw.holdDestroyNil = true
			}
			if len(wins) == 1 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						close(renderEntered)
						<-renderRelease
						renderDoneOrder.Store(seqCounter.Add(1))
						return nil
					}
					s.onClose = func() {
						surfCloseOrder.Store(seqCounter.Add(1))
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			origWin := wins[0]
			w1.plat = &offThreadOrderWindow{
				threadedFakeWindow: origWin,
				onOffThreadFalse: func() {
					offThreadFalseOrder.Store(seqCounter.Add(1))
				},
			}

			origWin.h.Frame(platform.FrameInfo{})
			<-renderEntered

			// During fallbackToInline -> rtStopping, reentrantly close w1 without HoldDestroy
			// (stopWindowBounded). Release render thread on the inner stopWindowBounded wait.
			var waitStep atomic.Int32
			plat.lastSignal().onWait = func() {
				switch waitStep.Add(1) {
				case 1:
					w1.Close()
				case 2:
					close(renderRelease)
				}
			}
			_, werr = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		r, c, o := renderDoneOrder.Load(), surfCloseOrder.Load(), offThreadFalseOrder.Load()
		if r == 0 || c == 0 || o == 0 || !(r < c && c < o) {
			t.Fatalf("expected render(%d) < surf.Close(%d) < SetOffThreadSurface(false)(%d)", r, c, o)
		}
	})

	t.Run("timed_out_executor_refuses_close_release_and_returns_false", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		gpuBE := &threadedFakeGPUBackend{}
		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			h := a.host.Load()
			exec := requireThreadedExec(t, h)
			exec.mu.Lock()
			exec.waitTimedOut = true
			exec.mu.Unlock()
			var holdCalled atomic.Int32
			lease := &closeLease{
				hold:    func() { holdCalled.Add(1) },
				counted: true,
			}
			exec.closeWindowAsync(w.host, lease, false)
			if exec.pendingAsyncCloses() != 0 {
				t.Fatalf("waitTimedOut closeWindowAsync mutated asyncCloses to %d", exec.pendingAsyncCloses())
			}
			exec.drainReceipts(h, false)
			if holdCalled.Load() != 0 {
				t.Fatalf("waitTimedOut closeWindowAsync released hold %d times, want 0", holdCalled.Load())
			}
			if stopped, stopPanic := exec.stopWindowBounded(h, w.host, time.Millisecond, false); stopped || stopPanic != nil {
				t.Fatalf("waitTimedOut stopWindowBounded = (%v, %v), want (false, nil)", stopped, stopPanic)
			}
			// Reset waitTimedOut so normal test teardown completes cleanly.
			exec.mu.Lock()
			exec.waitTimedOut = false
			exec.mu.Unlock()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})
}

type holdOrderWindow struct {
	*threadedFakeWindow
	onHoldRelease func()
}

func (w *holdOrderWindow) HoldDestroy() func() {
	return func() {
		w.holdReleaseCalls.Add(1)
		if w.onHoldRelease != nil {
			w.onHoldRelease()
		}
	}
}

type offThreadOrderWindow struct {
	*threadedFakeWindow
	onOffThreadFalse func()
}

func (w *offThreadOrderWindow) SetOffThreadSurface(active bool) {
	w.threadedFakeWindow.SetOffThreadSurface(active)
	if !active && w.onOffThreadFalse != nil {
		w.onOffThreadFalse()
	}
}

func TestThreadedRenderHiddenWindowDoesNotBypassRevokePermission(t *testing.T) {
	plat := newThreadedFakePlatform()
	var wins []*threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw := newThreadedTestWindow(plat, opts, h)
		fw.recordCompleteLog = true
		if len(wins) == 1 {
			fw.occluded = true // Start occluded to verify transient occlusion does not lock permitted=false.
		}
		wins = append(wins, fw)
		return fw, nil
	}
	gpuBE := &threadedFakeGPUBackend{}

	app := NewApp()
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w1, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 100}, Div().Style(NewStyle().Width(160).Height(100).Build()))
		if werr != nil {
			return werr
		}
		plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
		wins[0].h.Frame(platform.FrameInfo{})
		plat.drainUntil(t, time.Second, func() bool { return w1.host.presentedFrames == 1 })

		// Hide window (sets w1.hidden = true and calls revokeWindow -> slot.permitted = false)
		// while simulating a late Frame callback arriving before VisibilityChanged(false).
		w1.Hide()
		wins[0].h.Frame(platform.FrameInfo{})
		if w1.host.submittedGen != 1 {
			t.Fatalf("runFrameBody submitted frame for hidden window: submittedGen=%d", w1.host.submittedGen)
		}

		// Even direct submitFrame must honor slot.permitted == false and NOT re-enable it.
		h := a.host.Load()
		exec := requireThreadedExec(t, h)
		sc := w1.pipeline.render.presentedScene()
		w1.host.presentDirty = presentDirtyFrame
		exec.submitFrame(h, w1.host, sc, platform.FrameInfo{})
		exec.mu.Lock()
		stillRevoked := exec.slots[w1.host] != nil && !exec.slots[w1.host].permitted && !exec.slots[w1.host].hasPending
		exec.mu.Unlock()
		if !stillRevoked {
			t.Fatal("submitFrame bypassed revokeWindow by setting slot.permitted = true")
		}
		if w1.host.presentDirty&presentDirtyFrame == 0 {
			t.Fatal("rejected unpermitted submitFrame lost presentDirtyFrame")
		}

		// Window opened while transiently occluded must present once unoccluded without VisibilityChanged.
		w2, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 100}, Div().Style(NewStyle().Width(160).Height(100).Build()))
		if werr != nil {
			return werr
		}
		plat.drainUntil(t, time.Second, func() bool { return w2.host.surfaceState == realSurfaceReady })
		wins[1].occluded = false
		wins[1].h.Frame(platform.FrameInfo{})
		plat.drainUntil(t, time.Second, func() bool { return w2.host.presentedFrames == 1 })
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
}

func TestThreadedRenderDrainUIPumpDefersAtHostNonSafepoints(t *testing.T) {
	plat := newThreadedFakePlatform()
	plat.syncPostOnUIThread = true
	var fw *threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = newThreadedTestWindow(plat, opts, h)
		return fw, nil
	}
	gpuBE := &threadedFakeGPUBackend{}

	app := NewApp()
	plat.uiApp = app
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 100}, Div())
		if werr != nil {
			return werr
		}
		plat.drainUntil(t, time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })
		h := a.host.Load()

		// Without syncWaitDepth, synchronous Post inside a window frame/event tx (txDepth > 0)
		// must NOT run drainUIPump until endTx exits back to a host safepoint.
		var txPostRan int
		w.host.runTx(func() {
			a.Post(func() { txPostRan++ })
			if txPostRan != 0 {
				t.Fatalf("drainUIPump ran inside window tx (txDepth=%d, syncWaitDepth=%d)", w.host.txDepth, h.syncWaitDepth)
			}
		})
		if txPostRan != 1 {
			t.Fatalf("endTx safepoint did not flush deferred UI pump post: %d", txPostRan)
		}

		// Atomic tryEnterAnimBackpressure returns false when pending slot is empty (zero reentrant Post).
		exec := requireThreadedExec(t, h)
		if exec.tryEnterAnimBackpressure(w.host) {
			t.Fatal("tryEnterAnimBackpressure returned true when slot had no pending submission")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
}

func TestThreadedRenderOrphanOrderPreservesNewWindowPanicAndStopsWatchdog(t *testing.T) {
	plat := newThreadedFakePlatform()
	var wins []*threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw := newThreadedTestWindow(plat, opts, h)
		wins = append(wins, fw)
		return fw, nil
	}
	renderEntered := make(chan struct{})
	renderRelease := make(chan struct{})
	gpuBE := &threadedFakeGPUBackend{
		onNewSurface: func(seq int, s *threadedFakeSurface) error {
			if seq == 1 {
				s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
					select {
					case <-renderEntered:
					default:
						close(renderEntered)
					}
					<-renderRelease
					return nil
				}
			}
			return nil
		},
	}

	app := NewApp()
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div().Style(NewStyle().Width(120).Height(80).Build()))
		if werr != nil {
			return werr
		}
		w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div().Style(NewStyle().Width(120).Height(80).Build()))
		if werr != nil {
			return werr
		}
		plat.drainUntil(t, time.Second, func() bool {
			return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
		})
		// Present once on w2 so screenshotForAgent has a presented scene.
		wins[1].h.Frame(platform.FrameInfo{})
		plat.drainUntil(t, time.Second, func() bool { return w2.host.presentedFrames == 1 })

		oldExec := requireThreadedExec(t, a.host.Load())
		oldExec.stopWindowTimeout = 15 * time.Millisecond

		// Block render thread on w1, then queue a screenshot on w2 whose cancel callback opens
		// a new inline window wNew and panics.
		wins[0].h.Frame(platform.FrameInfo{})
		<-renderEntered

		var wNew *Window
		var newWinErr error
		var sawWatchdogStopped bool
		var sawW2Orphaned bool
		w2.screenshotForAgent(false, func(_ *image.RGBA, aerr *corebridge.AgentError) {
			if aerr == nil {
				return
			}
			oldExec.watchdog.mu.Lock()
			sawWatchdogStopped = oldExec.watchdog.stopped
			oldExec.watchdog.mu.Unlock()
			sawW2Orphaned = w2.host.surfaceState == realSurfaceOrphaned
			wNew, newWinErr = a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div())
			panic("orphan-cancel-callback-panic")
		})

		wins[0].holdDestroyNil = true
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			w1.Close()
		}()
		if recovered != "orphan-cancel-callback-panic" {
			t.Fatalf("orphanThreadedExecutor swallowed callback panic: recovered=%v", recovered)
		}
		if !sawWatchdogStopped || !sawW2Orphaned {
			t.Fatalf("pre-callback orphan state mismatch: watchdogStopped=%v w2Orphaned=%v",
				sawWatchdogStopped, sawW2Orphaned)
		}
		if newWinErr != nil || wNew == nil || wNew.host.surfaceState != realSurfaceReady {
			t.Fatalf("new inline window opened inside orphan cancel callback was corrupted: err=%v win=%v state=%v",
				newWinErr, wNew, wNew.host.surfaceState)
		}
		close(renderRelease)
		select {
		case <-oldExec.done:
		case <-time.After(time.Second):
			t.Fatal("abandoned render thread did not exit after release")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
}

func TestThreadedRenderStaleEpochAndClosedWindowSurfaceErrorsIgnored(t *testing.T) {
	plat := newThreadedFakePlatform()
	var wins []*threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw := newThreadedTestWindow(plat, opts, h)
		wins = append(wins, fw)
		return fw, nil
	}
	gpuBE := &threadedFakeGPUBackend{}

	app := NewApp()
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
		if werr != nil {
			return werr
		}
		w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
		if werr != nil {
			return werr
		}
		plat.drainUntil(t, time.Second, func() bool {
			return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
		})
		h := a.host.Load()
		curEpoch := h.currentDeviceEpoch()

		// 1) Stale deviceEpoch fatal receipts must be ignored completely.
		h.drainReceiptBatchPhaseA([]renderReceipt{
			{
				kind:        receiptSurfaceCreateFailed,
				wh:          w1.host,
				surfaceGen:  w1.host.surfaceGen,
				deviceEpoch: curEpoch - 1,
				err:         errors.New("stale-create-failed"),
			},
			{
				kind:        receiptFramePresented,
				wh:          w1.host,
				surfaceGen:  w1.host.surfaceGen,
				deviceEpoch: curEpoch - 1,
				err:         webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("stale-device-lost")),
			},
		}, nil, false)
		if h.fatalBarrier || h.hasPendingEffects() {
			t.Fatalf("stale deviceEpoch fatal receipt leaked: barrier=%v effects=%d", h.fatalBarrier, len(h.pendingEffects))
		}

		// 2) Closed window's StageSurface errors (both render and surface-create) must NOT kill sibling w2.
		w1.Close()
		h.drainReceiptBatchPhaseA([]renderReceipt{
			{
				kind:        receiptSurfaceCreateFailed,
				wh:          w1.host,
				surfaceGen:  w1.host.surfaceGen,
				deviceEpoch: curEpoch,
				err:         webgpu.WrapStage(webgpu.StageSurface, errors.New("closed-window-create-surface-err")),
			},
			{
				kind:        receiptFramePresented,
				wh:          w1.host,
				surfaceGen:  w1.host.surfaceGen,
				deviceEpoch: curEpoch,
				err:         webgpu.WrapStage(webgpu.StageSurface, errors.New("closed-window-surface-err")),
			},
		}, nil, false)
		if h.fatalBarrier || h.hasPendingEffects() || !w2.host.isOpen() {
			t.Fatalf("closed window StageSurface error escalated to global fatal: barrier=%v effects=%d w2Open=%v",
				h.fatalBarrier, len(h.pendingEffects), w2.host.isOpen())
		}

		// 3) Stale fatal effects queued before window close or epoch advance must be ignored at Step B,
		// clear any lingering fatalBarrier, and replay sibling visual/backpressure receipts staged behind it.
		h.fatalBarrier = true
		w2.host.animBackpressured = true
		w2.pipeline.tree.anim.active = true
		defer func() { w2.pipeline.tree.anim.active = false }()
		presentedBefore := w2.host.presentedFrames
		h.pendingEffects = append(h.pendingEffects,
			renderEffect{
				kind:        effectSurfaceCreateFailed,
				wh:          w1.host,
				surfaceGen:  w1.host.surfaceGen,
				deviceEpoch: curEpoch,
				err:         webgpu.WrapStage(webgpu.StageSurface, errors.New("stale-queued-create-surface")),
			},
			renderEffect{
				kind:        effectFatalGPUError,
				wh:          w2.host,
				surfaceGen:  w2.host.surfaceGen,
				deviceEpoch: curEpoch - 1,
				err:         webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("stale-queued-device-epoch")),
			},
		)
		// Sibling visual/backpressure and retry-wake receipts arriving while fatalBarrier is set
		// must stage behind the barrier instead of being dropped, then apply once the stale fatal is ignored.
		w2.host.frameRequested = false
		h.drainReceiptBatchPhaseA([]renderReceipt{
			{
				kind:        receiptSlotFreed,
				wh:          w2.host,
				surfaceGen:  w2.host.surfaceGen,
				deviceEpoch: curEpoch,
			},
			{
				kind:        receiptFramePresented,
				wh:          w2.host,
				submitGen:   w2.host.visualGen + 1,
				surfaceGen:  w2.host.surfaceGen,
				deviceEpoch: curEpoch,
				presented:   true,
			},
			{
				kind:        receiptFramePresented,
				wh:          w2.host,
				submitGen:   w2.host.visualGen + 2,
				surfaceGen:  w2.host.surfaceGen,
				deviceEpoch: curEpoch,
				presented:   false,
				err:         gpu.ErrRevoked,
			},
		}, nil, false)
		if !w2.host.animBackpressured || w2.host.presentedFrames != presentedBefore || w2.host.frameRequested {
			t.Fatalf("sibling visual/wake receipts bypassed fatalBarrier: backpressured=%v presented=%d->%d frameReq=%v",
				w2.host.animBackpressured, presentedBefore, w2.host.presentedFrames, w2.host.frameRequested)
		}
		h.drainPendingEffects()
		if h.fatalBarrier || h.isStopping() || plat.fatalCnt != 0 || !w2.host.isOpen() {
			t.Fatalf("stale queued fatal effects were not filtered/cleared: barrier=%v stopping=%v fatal=%d w2Open=%v",
				h.fatalBarrier, h.isStopping(), plat.fatalCnt, w2.host.isOpen())
		}
		if w2.host.animBackpressured || w2.host.presentedFrames != presentedBefore+1 || !w2.host.frameRequested {
			t.Fatalf("staged sibling visual/wake receipts did not replay after stale fatal cleared: backpressured=%v presented=%d->%d frameReq=%v",
				w2.host.animBackpressured, presentedBefore, w2.host.presentedFrames, w2.host.frameRequested)
		}

		// 4) Device-level StageDeviceLost on current epoch still escalates even if triggering window closed.
		h.drainReceiptBatchPhaseA([]renderReceipt{
			{
				kind:        receiptFramePresented,
				wh:          w1.host,
				surfaceGen:  w1.host.surfaceGen,
				deviceEpoch: curEpoch,
				err:         webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("current-epoch-device-lost")),
			},
		}, nil, false)
		if !h.fatalBarrier || !h.hasPendingEffects() {
			t.Fatalf("current-epoch StageDeviceLost failed to escalate: barrier=%v effects=%d", h.fatalBarrier, len(h.pendingEffects))
		}
		h.drainPendingEffects()
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
}

func TestThreadedRenderStopTeardownSealsCloseLeaseAdmission(t *testing.T) {
	t.Run("close_during_teardown_gpu_close_synthesizes_lease_receipt", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		gpuCloseEntered := make(chan struct{})
		gpuCloseRelease := make(chan struct{})
		var gpuCloseOnce sync.Once
		gpuBE := &threadedFakeGPUBackend{
			onClose: func() {
				gpuCloseOnce.Do(func() {
					close(gpuCloseEntered)
					<-gpuCloseRelease
				})
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			h := a.host.Load()
			exec := requireThreadedExec(t, h)
			sig := plat.lastSignal()
			if sig == nil {
				t.Fatal("missing spyNativeSignal")
			}

			var leaseSettled atomic.Int32
			var sawTeardownState atomic.Bool
			var injectedOnce atomic.Bool
			sig.onWait = func() {
				if !injectedOnce.CompareAndSwap(false, true) {
					return
				}
				select {
				case <-gpuCloseEntered:
				case <-time.After(time.Second):
					t.Error("render loop did not reach gpu.close() during stop teardown")
					close(gpuCloseRelease)
					return
				}
				exec.mu.Lock()
				sawTeardownState.Store(exec.runState == rtTeardown)
				exec.mu.Unlock()
				// Close arriving during rtTeardown (while gpu.close() runs) must synthesize
				// receiptWindowClosed immediately rather than queuing into a dead command loop.
				exec.closeWindowAsync(w1.host, &closeLease{
					hold:    func() { leaseSettled.Add(1) },
					counted: true,
				}, false)
				close(gpuCloseRelease)
			}

			// Trigger fallbackToInline to run shutdown() + finalizeStopped().
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			_ = w2
			// Actually trigger inline fallback via a requiresInline window.
			plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw := newThreadedTestWindow(plat, opts, h)
				fw.requiresInline = true
				wins = append(wins, fw)
				return fw, nil
			}
			w3, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			_ = w3

			if !sawTeardownState.Load() {
				t.Fatal("exec.runState was not rtTeardown while gpu.close() ran")
			}
			if leaseSettled.Load() != 1 || exec.pendingAsyncCloses() != 0 {
				t.Fatalf("closeLease during rtTeardown failed to settle: settled=%d asyncCloses=%d",
					leaseSettled.Load(), exec.pendingAsyncCloses())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("stop_teardown_retires_pending_create_surface_and_signals_wake", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		firstSurfEntered := make(chan struct{})
		firstSurfRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, _ *threadedFakeSurface) error {
				if seq == 1 {
					close(firstSurfEntered)
					<-firstSurfRelease
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			select {
			case <-firstSurfEntered:
			case <-time.After(time.Second):
				t.Fatal("first newSurface did not start")
			}
			// Open w2 while render thread is busy on w1's newSurface so w2's cmdCreateSurface queues.
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			_ = w1
			_ = w2

			h := a.host.Load()
			exec := requireThreadedExec(t, h)
			sig := plat.lastSignal()
			if sig == nil {
				t.Fatal("missing spyNativeSignal")
			}
			signalsBefore := sig.signalCalls.Load()
			var releasedOnce sync.Once
			sig.onWait = func() {
				releasedOnce.Do(func() { close(firstSurfRelease) })
			}
			if !exec.shutdown(h, time.Second) {
				t.Fatal("shutdown timed out while retiring queued cmdCreateSurface")
			}
			if sig.signalCalls.Load() <= signalsBefore {
				t.Fatalf("stop teardown did not signal wakeSig after retiring cmdCreateSurface: before=%d after=%d",
					signalsBefore, sig.signalCalls.Load())
			}
			exec.mu.Lock()
			remSlots := len(exec.slots)
			remCmds := len(exec.cmds)
			state := exec.runState
			exec.mu.Unlock()
			if remSlots != 0 || remCmds != 0 || state != rtStopped {
				t.Fatalf("post-shutdown teardown state = slots:%d cmds:%d state:%d, want 0/0/%d",
					remSlots, remCmds, state, rtStopped)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})
}

func TestThreadedRenderNestedTimeoutPreservesOrphanedStateAndClosedSignal(t *testing.T) {
	t.Run("fallback_outer_shutdown_after_nested_stop_timeout_keeps_orphaned_windows", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 2 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		var oldExec *threadedRenderExecutor
		var sig *spyNativeSignal
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			h := a.host.Load()
			oldExec = requireThreadedExec(t, h)
			oldExec.stopWindowTimeout = 10 * time.Millisecond
			oldExec.fallbackTimeout = time.Second
			sig = plat.lastSignal()

			// Block render thread on w1.
			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered
			h.fatalBarrier = true

			// While outer fallbackToInline waits in oldExec.shutdown, nest a stopWindowBounded
			// timeout on w1, then immediately release the render thread so wakeSig closes
			// before control returns to the outer shutdown loop.
			var nestedOnce atomic.Bool
			wins[0].holdDestroyNil = true
			sig.onWait = func() {
				if !nestedOnce.CompareAndSwap(false, true) {
					return
				}
				w1.Close()
				close(renderRelease)
				select {
				case <-oldExec.done:
				case <-time.After(time.Second):
					t.Error("abandoned render thread did not finish after release")
				}
			}

			epochBefore := h.currentDeviceEpoch()
			w3, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			_ = w3

			if w2.host.surfaceState != realSurfaceOrphaned {
				t.Fatalf("outer fallbackToInline overwrote sibling w2 state = %d, want realSurfaceOrphaned", w2.host.surfaceState)
			}
			if h.fatalBarrier {
				t.Fatal("orphanThreadedExecutor did not clear stale fatalBarrier")
			}
			if h.currentDeviceEpoch() != epochBefore+1 {
				t.Fatalf("deviceEpoch = %d, want single increment %d (duplicate orphan run)", h.currentDeviceEpoch(), epochBefore+1)
			}
			if plat.abandonedCalls.Load() != 1 {
				t.Fatalf("MarkRenderThreadAbandoned calls = %d, want 1", plat.abandonedCalls.Load())
			}
			if sig.postCloseOps.Load() != 0 {
				t.Fatalf("outer shutdown touched closed wakeSig %d times", sig.postCloseOps.Load())
			}
			if sig.closeCalls.Load() != 1 {
				t.Fatalf("symmetric wakeSig closeCalls = %d, want 1", sig.closeCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("outer_shutdown_exits_promptly_while_render_thread_remains_blocked", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 2 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		var oldExec *threadedRenderExecutor
		var sig *spyNativeSignal
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			h := a.host.Load()
			oldExec = requireThreadedExec(t, h)
			oldExec.stopWindowTimeout = 10 * time.Millisecond
			oldExec.fallbackTimeout = time.Second
			sig = plat.lastSignal()

			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered

			// Render thread stays blocked throughout outer fallbackToInline; nested
			// stopWindowBounded timeout must signal the outer wait immediately without
			// closing wakeSig while outer WaitOnUIThread is still on the stack.
			var nestedOnce atomic.Bool
			wins[0].holdDestroyNil = true
			sig.onWait = func() {
				if !nestedOnce.CompareAndSwap(false, true) {
					return
				}
				w1.Close()
			}

			start := time.Now()
			w3, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			elapsed := time.Since(start)
			if werr != nil {
				return werr
			}
			_ = w3
			if elapsed > 200*time.Millisecond {
				t.Fatalf("outer shutdown(1s) stalled instead of waking immediately on nested timeout: %v", elapsed)
			}
			if sig.postCloseOps.Load() != 0 {
				t.Fatalf("wakeSig was used after close: %d", sig.postCloseOps.Load())
			}
			if sig.closeCalls.Load() != 0 {
				t.Fatalf("wakeSig closed while blocked render thread was still running: %d", sig.closeCalls.Load())
			}
			if w2.host.surfaceState != realSurfaceOrphaned {
				t.Fatalf("w2 surfaceState = %d, want realSurfaceOrphaned", w2.host.surfaceState)
			}

			close(renderRelease)
			select {
			case <-oldExec.done:
			case <-time.After(time.Second):
				t.Fatal("abandoned render thread did not exit after release")
			}
			// Wait for loop defer post-close(done) symmetric signal close.
			plat.drainUntil(t, time.Second, func() bool { return sig.closeCalls.Load() == 1 })
			if sig.postCloseOps.Load() != 0 {
				t.Fatalf("wakeSig was used after render-thread symmetric close: %d", sig.postCloseOps.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("outer_wait_sync_resize_exits_promptly_while_render_thread_remains_blocked", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			h := a.host.Load()
			oldExec := requireThreadedExec(t, h)
			oldExec.stopWindowTimeout = 10 * time.Millisecond
			sig := plat.lastSignal()

			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered

			var nestedOnce atomic.Bool
			wins[0].holdDestroyNil = true
			sig.onWait = func() {
				if !nestedOnce.CompareAndSwap(false, true) {
					return
				}
				w1.Close()
			}

			w2.host.displayInterval = 250 * time.Millisecond
			start := time.Now()
			wins[1].h.Frame(platform.FrameInfo{SyncResize: true})
			elapsed := time.Since(start)
			if elapsed > 120*time.Millisecond {
				t.Fatalf("outer waitSyncResize(250ms) stalled instead of waking immediately on nested timeout: %v", elapsed)
			}
			if sig.postCloseOps.Load() != 0 {
				t.Fatalf("wakeSig was used after close: %d", sig.postCloseOps.Load())
			}
			if w2.host.surfaceState != realSurfaceOrphaned {
				t.Fatalf("w2 surfaceState = %d, want realSurfaceOrphaned", w2.host.surfaceState)
			}

			close(renderRelease)
			select {
			case <-oldExec.done:
			case <-time.After(time.Second):
				t.Fatal("abandoned render thread did not exit after release")
			}
			plat.drainUntil(t, time.Second, func() bool { return sig.closeCalls.Load() == 1 })
			if sig.postCloseOps.Load() != 0 {
				t.Fatalf("wakeSig was used after render-thread symmetric close: %d", sig.postCloseOps.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("wait_sync_resize_aborts_immediately_when_nested_timeout_orphans_executor", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			h := a.host.Load()
			oldExec := requireThreadedExec(t, h)
			oldExec.stopWindowTimeout = 10 * time.Millisecond
			sig := plat.lastSignal()

			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered

			var nestedOnce atomic.Bool
			wins[0].holdDestroyNil = true
			sig.onWait = func() {
				if !nestedOnce.CompareAndSwap(false, true) {
					return
				}
				w1.Close()
				close(renderRelease)
				select {
				case <-oldExec.done:
				case <-time.After(time.Second):
					t.Error("abandoned render thread did not finish after release")
				}
			}

			w2.host.displayInterval = 200 * time.Millisecond
			start := time.Now()
			wins[1].h.Frame(platform.FrameInfo{SyncResize: true})
			if elapsed := time.Since(start); elapsed > 120*time.Millisecond {
				t.Fatalf("waitSyncResize did not abort immediately after nested orphan: %v", elapsed)
			}
			if sig.postCloseOps.Load() != 0 {
				t.Fatalf("waitSyncResize touched closed wakeSig %d times", sig.postCloseOps.Load())
			}
			if sig.closeCalls.Load() != 1 {
				t.Fatalf("symmetric wakeSig closeCalls = %d, want 1", sig.closeCalls.Load())
			}
			if w2.host.surfaceState != realSurfaceOrphaned {
				t.Fatalf("w2 surfaceState = %d, want realSurfaceOrphaned", w2.host.surfaceState)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("shutdown_sync_after_nested_timeout_skips_duplicate_abandon", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		var oldExec *threadedRenderExecutor
		var sig *spyNativeSignal
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			h := a.host.Load()
			oldExec = requireThreadedExec(t, h)
			oldExec.shutdownTimeout = time.Second
			sig = plat.lastSignal()

			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered

			// During shutdownSync's oldExec.shutdown wait, orphan oldExec inside onWait and
			// let the render thread exit before returning to shutdownSync.
			var nestedOnce atomic.Bool
			sig.onWait = func() {
				if !nestedOnce.CompareAndSwap(false, true) {
					return
				}
				h.orphanThreadedExecutor(oldExec, "nested-shutdown-orphan")
				close(renderRelease)
				select {
				case <-oldExec.done:
				case <-time.After(time.Second):
					t.Error("abandoned render thread did not exit")
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		if plat.abandonedCalls.Load() != 1 {
			t.Fatalf("shutdownSync re-ran abandonment after nested orphan: calls=%d", plat.abandonedCalls.Load())
		}
		if sig.postCloseOps.Load() != 0 {
			t.Fatalf("shutdownSync touched closed wakeSig %d times", sig.postCloseOps.Load())
		}
		if sig.closeCalls.Load() != 1 {
			t.Fatalf("symmetric wakeSig closeCalls = %d, want 1", sig.closeCalls.Load())
		}
	})
}

func TestThreadedRenderFallbackCallbacksSeeInlineExecutor(t *testing.T) {
	t.Run("screenshot_cancel_callback_closes_deferred_destroy_sibling", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 2 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			// Ensure w1 has a presented scene for screenshot, then block the next render so
			// the screenshot stays queued while fallbackToInline runs shutdown().
			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered
			close(renderRelease)
			plat.drainUntil(t, time.Second, func() bool { return w1.host.presentedFrames >= 1 })

			// Re-arm a fresh blocking render on w1 so the queued screenshot is unstarted at fallback.
			blockRender := make(chan struct{})
			unblockRender := make(chan struct{})
			gpuBE.surfaces[0].onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
				select {
				case <-blockRender:
				default:
					close(blockRender)
				}
				<-unblockRender
				return nil
			}
			w1.host.presentDirty |= presentDirtyFrame
			wins[0].h.Frame(platform.FrameInfo{})
			select {
			case <-blockRender:
			case <-time.After(time.Second):
				t.Fatal("second render frame did not enter onRender")
			}

			h := a.host.Load()
			oldExec := requireThreadedExec(t, h)
			sig := plat.lastSignal()
			var releaseOnce sync.Once
			sig.onWait = func() {
				releaseOnce.Do(func() { close(unblockRender) })
			}

			var sawInlineInCancel bool
			var w4 *Window
			var w4Err error
			w1.screenshotForAgent(false, func(_ *image.RGBA, aerr *corebridge.AgentError) {
				if aerr == nil {
					return
				}
				sawInlineInCancel = !a.host.Load().executor().isThreadedActive()
				w2.Close()
				w4, w4Err = a.OpenWindow(WindowOptions{Width: 80, Height: 60}, Div())
			})

			// Open w3 (requiresInline) to trigger fallbackToInline().
			w3, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			_ = w3

			if !sawInlineInCancel {
				t.Fatal("screenshot cancel callback during fallbackToInline still observed threaded executor")
			}
			if !w2.Closed() || oldExec.pendingAsyncCloses() != 0 {
				t.Fatalf("sibling close during fallback cancel callback leaked lease: closed=%v asyncCloses=%d",
					w2.Closed(), oldExec.pendingAsyncCloses())
			}
			if w4Err != nil || w4 == nil || w4.host.surface == nil || w4.host.surfaceState != realSurfaceReady {
				t.Fatalf("inline window opened during fallback cancel callback was corrupted: err=%v win=%v", w4Err, w4)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("hold_release_callback_closes_deferred_destroy_sibling", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 2 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})

			h := a.host.Load()
			oldExec := requireThreadedExec(t, h)
			var sawInlineInHoldRelease bool
			wins[0].onHoldRelease = func() {
				sawInlineInHoldRelease = !a.host.Load().executor().isThreadedActive()
				w2.Close()
			}
			// Inject an undrained close receipt on w1 so oldExec.finalizeStopped runs
			// wins[0].onHoldRelease directly during fallbackToInline Stage 2.
			oldExec.mu.Lock()
			oldExec.asyncCloses++
			oldExec.receipts = append(oldExec.receipts, renderReceipt{
				kind:       receiptWindowClosed,
				wh:         w1.host,
				closeLease: &closeLease{hold: wins[0].HoldDestroy(), counted: true},
			})
			oldExec.mu.Unlock()
			// Also verify fallback clears any stale fatalBarrier from old epoch.
			h.fatalBarrier = true

			w3, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			if !sawInlineInHoldRelease {
				t.Fatal("hold release callback during fallbackToInline still observed threaded executor")
			}
			if h.fatalBarrier {
				t.Fatal("fallbackToInline did not clear stale fatalBarrier")
			}
			if !w2.Closed() || oldExec.pendingAsyncCloses() != 0 {
				t.Fatalf("sibling close during hold release leaked lease: closed=%v asyncCloses=%d",
					w2.Closed(), oldExec.pendingAsyncCloses())
			}
			wins[2].h.Frame(platform.FrameInfo{})
			if w3.host.presentedFrames != 1 {
				t.Fatalf("inline w3 presentedFrames = %d, want 1", w3.host.presentedFrames)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("off_thread_reset_panic_still_finalizes_old_executor_and_wakes_siblings", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 2 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})

			h := a.host.Load()
			oldExec := requireThreadedExec(t, h)
			sig := plat.lastSignal()
			wins[0].onSetOffThread = func(active bool) {
				if !active {
					panic("offthread-reset-boom")
				}
			}
			// Inject an undrained close lease so finalizeStopped must still settle it despite reset panic.
			var leaseSettled atomic.Int32
			oldExec.mu.Lock()
			oldExec.asyncCloses++
			oldExec.receipts = append(oldExec.receipts, renderReceipt{
				kind:       receiptWindowClosed,
				wh:         w1.host,
				closeLease: &closeLease{hold: func() { leaseSettled.Add(1) }, counted: true},
			})
			oldExec.mu.Unlock()
			w2.host.frameRequested = false

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				_, _ = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			}()
			if recovered != "offthread-reset-boom" {
				t.Fatalf("fallbackToInline panic = %v, want offthread-reset-boom", recovered)
			}
			if h.executor().isThreadedActive() {
				t.Fatal("host remained on old threaded executor after reset panic")
			}
			if w2.host.surfaceState != realSurfaceNone || !w2.host.frameRequested {
				t.Fatalf("sibling w2 was not reset and woken after reset panic: state=%d frameReq=%v",
					w2.host.surfaceState, w2.host.frameRequested)
			}
			if leaseSettled.Load() != 1 || oldExec.pendingAsyncCloses() != 0 || sig.closeCalls.Load() != 1 {
				t.Fatalf("oldExec finalizeStopped skipped after reset panic: lease=%d asyncCloses=%d sigClose=%d",
					leaseSettled.Load(), oldExec.pendingAsyncCloses(), sig.closeCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("nested_normal_fallback_during_outer_wait_keeps_signal_open_until_outer_exit", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 2 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			h := a.host.Load()
			oldExec := requireThreadedExec(t, h)
			oldExec.fallbackTimeout = time.Second
			sig := plat.lastSignal()

			// Block render thread on w1 so outer waitSyncResize on w2 enters WaitOnUIThread (uiWaitDepth == 1).
			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered

			var nestedOnce atomic.Bool
			var closeCallsDuringOuter int32
			var w3 *Window
			var w3Err error
			sig.onWait = func() {
				if !nestedOnce.CompareAndSwap(false, true) {
					return
				}
				// Release render thread so nested normal fallbackToInline stops cleanly (not timeout).
				close(renderRelease)
				w3, w3Err = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				closeCallsDuringOuter = sig.closeCalls.Load()
			}

			w2.host.displayInterval = 250 * time.Millisecond
			wins[1].h.Frame(platform.FrameInfo{SyncResize: true})

			if w3Err != nil || w3 == nil || w3.host.surface == nil {
				t.Fatalf("nested inline window open failed: win=%v err=%v", w3, w3Err)
			}
			if closeCallsDuringOuter != 0 {
				t.Fatalf("finalizeStopped closed wakeSig while outer wait was still active: closeCalls=%d", closeCallsDuringOuter)
			}
			if sig.postCloseOps.Load() != 0 || sig.closeCalls.Load() != 1 {
				t.Fatalf("signal close accounting after outer wait exit = postCloseOps:%d closeCalls:%d, want 0/1",
					sig.postCloseOps.Load(), sig.closeCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("nested_normal_fallback_preserves_new_inline_window_surface_and_single_epoch", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) >= 2 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			h := a.host.Load()
			oldExec := requireThreadedExec(t, h)
			oldExec.fallbackTimeout = time.Second
			sig := plat.lastSignal()

			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered

			epochBefore := h.currentDeviceEpoch()
			var nestedOnce atomic.Bool
			var wInner *Window
			var wInnerErr error
			var wInnerSurf renderSurface
			var epochAfterInner uint64
			sig.onWait = func() {
				if !nestedOnce.CompareAndSwap(false, true) {
					return
				}
				close(renderRelease)
				// Nested OpenWindow (requiresInline) triggers an inner normal fallbackToInline
				// and immediately creates an inline surface on wInner.
				wInner, wInnerErr = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				if wInner != nil && wInner.host != nil {
					wInnerSurf = wInner.host.surface
				}
				epochAfterInner = h.currentDeviceEpoch()
			}

			// Outer OpenWindow (requiresInline) enters fallbackToInline -> oldExec.shutdown.
			wOuter, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			_ = wOuter

			if wInnerErr != nil || wInner == nil || wInnerSurf == nil {
				t.Fatalf("inner inline window did not create surface: win=%v err=%v surf=%v", wInner, wInnerErr, wInnerSurf)
			}
			if wInner.host.surface != wInnerSurf || wInner.host.surfaceState != realSurfaceReady {
				t.Fatalf("outer fallbackToInline wiped inner inline window surface: surf=%v (want %v) state=%d",
					wInner.host.surface, wInnerSurf, wInner.host.surfaceState)
			}
			if epochAfterInner != epochBefore+1 || h.currentDeviceEpoch() != epochBefore+1 {
				t.Fatalf("deviceEpoch incremented more than once: before=%d inner=%d final=%d",
					epochBefore, epochAfterInner, h.currentDeviceEpoch())
			}
			if sig.postCloseOps.Load() != 0 || sig.closeCalls.Load() != 1 {
				t.Fatalf("signal close accounting after nested fallback = postCloseOps:%d closeCalls:%d, want 0/1",
					sig.postCloseOps.Load(), sig.closeCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("wake_visible_windows_isolates_request_frame_panic_and_reentrant_close_across_siblings", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 2 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})

			w1.host.frameRequested = false
			w2.host.frameRequested = false
			// Closing w1 inside RequestFrame mutates h.app.windows; cloning plus per-window
			// recover guarantees sibling w2 is neither skipped nor blocked by w1's panic.
			wins[0].onRequestFrame = func() {
				w1.Close()
				panic("wake-frame-boom")
			}

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				_, _ = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			}()
			if recovered != "wake-frame-boom" {
				t.Fatalf("wakeVisibleOpenWindows panic = %v, want wake-frame-boom", recovered)
			}
			if !w1.Closed() || !w2.host.frameRequested {
				t.Fatalf("reentrant close/panic during wakeVisibleOpenWindows skipped sibling w2: w1Closed=%v w2FrameReq=%v",
					w1.Closed(), w2.host.frameRequested)
			}

			// Verify isOccluded() panic inside wakeVisibleOpenWindows is also isolated and does not skip siblings.
			w3, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2.host.frameRequested = false
			w3.host.frameRequested = false
			wins[1].onOccluded = func() bool {
				panic("occluded-probe-boom")
			}
			wakePanic := a.host.Load().wakeVisibleOpenWindows()
			wins[1].onOccluded = nil
			if wakePanic != "occluded-probe-boom" {
				t.Fatalf("wakeVisibleOpenWindows occluded panic = %v, want occluded-probe-boom", wakePanic)
			}
			if !w3.host.frameRequested {
				t.Fatal("sibling w3 was not woken after w2 isOccluded() panicked")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("submit_sync_resize_after_replaced_complete_present_normal_fallback_skips_closed_signal", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 1 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			h := a.host.Load()
			oldExec := requireThreadedExec(t, h)
			sig := plat.lastSignal()

			// Frame 1 blocks render thread; Frame 2 queues in slot.pending with a CompletePresent hook.
			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered
			w1.host.presentDirty |= presentDirtyFrame
			wins[0].h.Frame(platform.FrameInfo{})

			// Frame 3 (SyncResize) replaces Frame 2 in slot.pending while uiWaitDepth == 0.
			// Inside replaced Frame 2's CompletePresent, trigger a normal fallbackToInline that
			// stops oldExec and closes wakeSig before submitFrame enters waitSyncResize.
			var triggeredOnce atomic.Bool
			var w2Err error
			wins[0].completePresentFn = func(_ platform.PresentationFrame, presented bool) {
				if presented || !triggeredOnce.CompareAndSwap(false, true) {
					return
				}
				close(renderRelease)
				_, w2Err = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			}

			w1.host.presentDirty |= presentDirtyFrame
			wins[0].h.Frame(platform.FrameInfo{SyncResize: true})
			if w2Err != nil {
				t.Fatalf("fallback OpenWindow inside CompletePresent failed: %v", w2Err)
			}
			if !triggeredOnce.Load() {
				t.Fatal("CompletePresent replacement hook did not fire")
			}
			if sig.postCloseOps.Load() != 0 || sig.closeCalls.Load() != 1 {
				t.Fatalf("waitSyncResize touched closed wakeSig after CompletePresent normal fallback: postClose=%d closeCalls=%d",
					sig.postCloseOps.Load(), sig.closeCalls.Load())
			}
			_ = oldExec
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("stop_window_bounded_defers_retired_complete_present_panic_until_surface_closed", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			sig := plat.lastSignal()

			// Frame 1 blocks render thread (inFlight); Frame 2 queues in slot.pending.
			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered
			w1.host.presentDirty |= presentDirtyFrame
			wins[0].h.Frame(platform.FrameInfo{})

			// Release Frame 1 once stopWindowBounded enters its bounded wait loop so surface
			// closes cleanly before retired Frame 2's CompletePresent runs and panics.
			var releasedOnce sync.Once
			sig.onWait = func() {
				releasedOnce.Do(func() { close(renderRelease) })
			}
			var closeCntAtRetiredCB int
			wins[0].holdDestroyNil = true
			wins[0].completePresentFn = func(_ platform.PresentationFrame, presented bool) {
				if presented {
					return
				}
				gpuBE.surfaces[0].mu.Lock()
				closeCntAtRetiredCB = gpuBE.surfaces[0].closeCnt
				gpuBE.surfaces[0].mu.Unlock()
				panic("retired-complete-present-boom")
			}

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				w1.Close()
			}()
			if recovered != "retired-complete-present-boom" {
				t.Fatalf("stopWindowBounded lost retired CompletePresent panic: got %v", recovered)
			}
			if closeCntAtRetiredCB != 1 {
				t.Fatalf("retired CompletePresent ran before render thread closed surface: closeCnt=%d, want 1", closeCntAtRetiredCB)
			}
			wins[0].mu.Lock()
			offHist := slices.Clone(wins[0].offThreadHistory)
			wins[0].mu.Unlock()
			if !slices.Equal(offHist, []bool{true, false}) || w1.host.offThreadSurface {
				t.Fatalf("retired CompletePresent panic skipped SetOffThreadSurface(false): history=%v flag=%v", offHist, w1.host.offThreadSurface)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("stop_window_bounded_wait_drain_panic_still_waits_for_surface_close_and_clears_off_thread", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			h := a.host.Load()
			exec := requireThreadedExec(t, h)
			sig := plat.lastSignal()

			// Frame 1 blocks render thread; Frame 2 queues in slot.pending; also seed an undrained
			// Step A2 CompletePresent receipt whose callback panics inside the bounded wait loop.
			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered
			w1.host.presentDirty |= presentDirtyFrame
			wins[0].h.Frame(platform.FrameInfo{})

			exec.mu.Lock()
			exec.receipts = append(exec.receipts, renderReceipt{
				kind:         receiptFramePresented,
				wh:           w1.host,
				submitGen:    1,
				surfaceGen:   w1.host.surfaceGen,
				deviceEpoch:  h.currentDeviceEpoch(),
				presentCtrl:  wins[0],
				presentFrame: sharedThreadedPresFrame,
				presented:    true,
			})
			exec.mu.Unlock()

			var releasedOnce sync.Once
			sig.onWait = func() {
				releasedOnce.Do(func() { close(renderRelease) })
			}
			var retiredCloseCnt atomic.Int32
			var drainPanicTriggered atomic.Bool
			wins[0].holdDestroyNil = true
			wins[0].completePresentFn = func(_ platform.PresentationFrame, presented bool) {
				if presented && drainPanicTriggered.CompareAndSwap(false, true) {
					panic("wait-drain-step-a2-boom")
				}
				if !presented {
					gpuBE.surfaces[0].mu.Lock()
					retiredCloseCnt.Store(int32(gpuBE.surfaces[0].closeCnt))
					gpuBE.surfaces[0].mu.Unlock()
				}
			}

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				w1.Close()
			}()
			if recovered != "wait-drain-step-a2-boom" {
				t.Fatalf("stopWindowBounded lost wait-drain Step A2 panic: got %v", recovered)
			}
			gpuBE.surfaces[0].mu.Lock()
			closeCnt := gpuBE.surfaces[0].closeCnt
			gpuBE.surfaces[0].mu.Unlock()
			if closeCnt != 1 || retiredCloseCnt.Load() != 1 {
				t.Fatalf("wait-drain panic exited before surface closed: closeCnt=%d retiredCloseCnt=%d", closeCnt, retiredCloseCnt.Load())
			}
			wins[0].mu.Lock()
			offHist := slices.Clone(wins[0].offThreadHistory)
			wins[0].mu.Unlock()
			if !slices.Equal(offHist, []bool{true, false}) || w1.host.offThreadSurface {
				t.Fatalf("wait-drain panic skipped SetOffThreadSurface(false): history=%v flag=%v", offHist, w1.host.offThreadSurface)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("stop_window_bounded_unexpected_wait_panic_orphans_executor_and_skips_retired_callback", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			h := a.host.Load()
			oldExec := requireThreadedExec(t, h)
			sig := plat.lastSignal()

			// Frame 1 stays blocked on render thread; Frame 2 sits in slot.pending.
			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered
			w1.host.presentDirty |= presentDirtyFrame
			wins[0].h.Frame(platform.FrameInfo{})

			var retiredCompleteCalls atomic.Int32
			wins[0].holdDestroyNil = true
			wins[0].completePresentFn = func(_ platform.PresentationFrame, presented bool) {
				if !presented {
					retiredCompleteCalls.Add(1)
				}
			}
			var waitPanicked atomic.Bool
			sig.onWait = func() {
				if waitPanicked.CompareAndSwap(false, true) {
					panic("unexpected-wait-signal-boom")
				}
			}

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				w1.Close()
			}()
			if recovered != "unexpected-wait-signal-boom" {
				t.Fatalf("unexpected wait panic mismatch: got %v", recovered)
			}
			if !oldExec.isDestroyAbandoned() || h.executor().isThreadedActive() || plat.abandonedCalls.Load() < 1 {
				t.Fatalf("unexpected wait unwind did not orphan executor: abandoned=%v threadedActive=%v abandonedCalls=%d",
					oldExec.isDestroyAbandoned(), h.executor().isThreadedActive(), plat.abandonedCalls.Load())
			}
			if retiredCompleteCalls.Load() != 0 {
				t.Fatalf("aborted stopWindowBounded called retired CompletePresent(false) %d times, want 0", retiredCompleteCalls.Load())
			}
			wins[0].mu.Lock()
			offHist := slices.Clone(wins[0].offThreadHistory)
			wins[0].mu.Unlock()
			if !slices.Equal(offHist, []bool{true}) {
				t.Fatalf("aborted stopWindowBounded must not clear SetOffThreadSurface while orphaned: history=%v", offHist)
			}
			close(renderRelease)
			select {
			case <-oldExec.done:
			case <-time.After(time.Second):
				t.Fatal("abandoned render thread did not exit after release")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("stop_window_bounded_wait_drain_complete_present_normal_fallback_skips_closed_signal", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 1 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			h := a.host.Load()
			exec := requireThreadedExec(t, h)
			sig := plat.lastSignal()

			// Frame 1 blocks render thread; also seed an undrained receipt so stopWindowBounded's
			// drainReceipts(h, true) runs CompletePresent and triggers normal fallbackToInline().
			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered
			exec.mu.Lock()
			exec.receipts = append(exec.receipts, renderReceipt{
				kind:         receiptFramePresented,
				wh:           w1.host,
				submitGen:    1,
				surfaceGen:   w1.host.surfaceGen,
				deviceEpoch:  h.currentDeviceEpoch(),
				presentCtrl:  wins[0],
				presentFrame: sharedThreadedPresFrame,
				presented:    true,
			})
			exec.mu.Unlock()

			var triggeredOnce atomic.Bool
			var w2Err error
			wins[0].holdDestroyNil = true
			wins[0].completePresentFn = func(_ platform.PresentationFrame, presented bool) {
				if !presented || !triggeredOnce.CompareAndSwap(false, true) {
					return
				}
				close(renderRelease)
				_, w2Err = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			}

			w1.Close()
			if w2Err != nil {
				t.Fatalf("fallback OpenWindow inside wait drain CompletePresent failed: %v", w2Err)
			}
			if !triggeredOnce.Load() {
				t.Fatal("wait drain CompletePresent hook did not fire")
			}
			if sig.postCloseOps.Load() != 0 || sig.closeCalls.Load() != 1 {
				t.Fatalf("stopWindowBounded touched closed wakeSig after normal fallback: postClose=%d closeCalls=%d",
					sig.postCloseOps.Load(), sig.closeCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("opening_set_off_thread_reentrant_fallback_creates_inline_surface", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 2 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			oldExec := requireThreadedExec(t, a.host.Load())

			// Reentrantly switch to inline while w2 runs SetOffThreadSurface(true) BEFORE registerWindow.
			var triggered atomic.Bool
			var w3Err error
			plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw := newThreadedTestWindow(plat, opts, h)
				idx := len(wins)
				switch idx {
				case 1:
					fw.onSetOffThread = func(active bool) {
						if active && triggered.CompareAndSwap(false, true) {
							_, w3Err = a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div())
						}
					}
				case 2:
					fw.requiresInline = true
				}
				wins = append(wins, fw)
				return fw, nil
			}

			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			if w3Err != nil || !triggered.Load() {
				t.Fatalf("reentrant SetOffThreadSurface(true) fallback failed: triggered=%v err=%v", triggered.Load(), w3Err)
			}
			if w2.host.surface == nil || w2.host.surfaceState != realSurfaceReady || w2.host.offThreadSurface {
				t.Fatalf("w2 was not reconciled to inline after SetOffThreadSurface(true) fallback: surf=%v state=%d offThread=%v",
					w2.host.surface, w2.host.surfaceState, w2.host.offThreadSurface)
			}
			wins[1].mu.Lock()
			w2OffHist := slices.Clone(wins[1].offThreadHistory)
			wins[1].mu.Unlock()
			if !slices.Equal(w2OffHist, []bool{true, false}) {
				t.Fatalf("w2 offThreadHistory = %v, want [true false]", w2OffHist)
			}
			oldExec.mu.Lock()
			oldSlots := len(oldExec.slots)
			oldExec.mu.Unlock()
			gpuBE.mu.Lock()
			newSurfCalls := gpuBE.newSurfCalls
			w1SurfCloseCnt := gpuBE.surfaces[0].closeCnt
			gpuBE.mu.Unlock()
			if oldSlots != 0 || newSurfCalls != 3 || w1SurfCloseCnt != 1 {
				t.Fatalf("SetOffThreadSurface fallback resource mismatch: oldSlots=%d newSurfCalls=%d w1CloseCnt=%d",
					oldSlots, newSurfCalls, w1SurfCloseCnt)
			}
			wins[1].h.Frame(platform.FrameInfo{})
			if w2.host.presentedFrames != 1 {
				t.Fatalf("reconciled inline w2 presentedFrames = %d, want 1", w2.host.presentedFrames)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("opening_set_off_thread_panic_aborts_and_clears_off_thread_owner", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw := newThreadedTestWindow(plat, opts, h)
				if len(wins) == 1 {
					fw.onSetOffThread = func(active bool) {
						if active {
							panic("set-off-thread-open-boom")
						}
					}
				}
				wins = append(wins, fw)
				return fw, nil
			}
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				_, _ = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			}()
			if recovered != "set-off-thread-open-boom" {
				t.Fatalf("SetOffThreadSurface(true) panic lost: got %v", recovered)
			}
			wins[1].mu.Lock()
			w2OffHist := slices.Clone(wins[1].offThreadHistory)
			wins[1].mu.Unlock()
			if !slices.Equal(w2OffHist, []bool{true, false}) {
				t.Fatalf("abortOpening did not symmetrically clear SetOffThreadSurface(false): history=%v", w2OffHist)
			}
			if len(a.windows) != 1 || wins[1].closeCnt != 1 {
				t.Fatalf("aborted opening window leaked: windows=%d closeCnt=%d", len(a.windows), wins[1].closeCnt)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("opening_sync_geometry_reentrant_fallback_and_orphan_reconcile_surface_state", func(t *testing.T) {
		// Case A: normal fallbackToInline inside syncNativeGeometry(true) after registerWindow.
		t.Run("normal_fallback", func(t *testing.T) {
			plat := newThreadedFakePlatform()
			var wins []*threadedFakeWindow
			gpuBE := &threadedFakeGPUBackend{}

			app := NewApp()
			err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw := newThreadedTestWindow(plat, opts, h)
					wins = append(wins, fw)
					return fw, nil
				}
				w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				if werr != nil {
					return werr
				}
				plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
				oldExec := requireThreadedExec(t, a.host.Load())

				var triggered atomic.Bool
				var w3Err error
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw := newThreadedTestWindow(plat, opts, h)
					idx := len(wins)
					wins = append(wins, fw)
					if idx == 1 {
						return &geometryThreadedFakeWindow{
							threadedFakeWindow: fw,
							onState: func() {
								if triggered.CompareAndSwap(false, true) {
									_, w3Err = a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div())
								}
							},
						}, nil
					}
					if idx == 2 {
						fw.requiresInline = true
					}
					return fw, nil
				}

				w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				if werr != nil {
					return werr
				}
				if w3Err != nil || !triggered.Load() {
					t.Fatalf("syncNativeGeometry normal fallback failed: triggered=%v err=%v", triggered.Load(), w3Err)
				}
				if w2.host.surface == nil || w2.host.surfaceState != realSurfaceReady || w2.host.offThreadSurface {
					t.Fatalf("w2 was not reconciled to inline after syncNativeGeometry fallback: surf=%v state=%d offThread=%v",
						w2.host.surface, w2.host.surfaceState, w2.host.offThreadSurface)
				}
				wins[1].mu.Lock()
				w2OffHist := slices.Clone(wins[1].offThreadHistory)
				wins[1].mu.Unlock()
				if !slices.Equal(w2OffHist, []bool{true, false}) {
					t.Fatalf("syncNativeGeometry fallback w2 offThreadHistory = %v, want [true false]", w2OffHist)
				}
				oldExec.mu.Lock()
				oldSlots := len(oldExec.slots)
				oldExec.mu.Unlock()
				gpuBE.mu.Lock()
				totalNewSurf := gpuBE.newSurfCalls
				closedThreaded := 0
				for _, s := range gpuBE.surfaces {
					if s != w2.host.surface && s != a.windows[2].host.surface {
						s.mu.Lock()
						closedThreaded += s.closeCnt
						s.mu.Unlock()
					}
				}
				gpuBE.mu.Unlock()
				if oldSlots != 0 || totalNewSurf < 3 || closedThreaded < 1 {
					t.Fatalf("syncNativeGeometry fallback resource mismatch: oldSlots=%d newSurf=%d closedThreaded=%d",
						oldSlots, totalNewSurf, closedThreaded)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatformWithMode: %v", err)
			}
		})

		// Case B: orphanThreadedExecutor inside syncNativeGeometry(true) after registerWindow.
		t.Run("orphan_abandoned_executor", func(t *testing.T) {
			plat := newThreadedFakePlatform()
			var wins []*threadedFakeWindow
			renderEntered := make(chan struct{})
			renderRelease := make(chan struct{})
			gpuBE := &threadedFakeGPUBackend{
				onNewSurface: func(seq int, s *threadedFakeSurface) error {
					if seq == 1 {
						s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
							select {
							case <-renderEntered:
							default:
								close(renderEntered)
							}
							<-renderRelease
							return nil
						}
					}
					return nil
				},
			}

			app := NewApp()
			err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw := newThreadedTestWindow(plat, opts, h)
					wins = append(wins, fw)
					return fw, nil
				}
				w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				if werr != nil {
					return werr
				}
				plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
				oldExec := requireThreadedExec(t, a.host.Load())
				oldExec.stopWindowTimeout = 10 * time.Millisecond

				wins[0].h.Frame(platform.FrameInfo{})
				<-renderEntered
				wins[0].holdDestroyNil = true

				var triggered atomic.Bool
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw := newThreadedTestWindow(plat, opts, h)
					wins = append(wins, fw)
					return &geometryThreadedFakeWindow{
						threadedFakeWindow: fw,
						onState: func() {
							if triggered.CompareAndSwap(false, true) {
								// Closing blocked w1 times out and orphans oldExec while w2 was
								// already registered on oldExec before syncNativeGeometry(true).
								w1.Close()
							}
						},
					}, nil
				}

				w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				if werr != nil {
					return werr
				}
				if !triggered.Load() {
					t.Fatal("syncNativeGeometry orphan trigger did not fire")
				}
				if w2.host.surface != nil || w2.host.surfaceState != realSurfaceOrphaned || !w2.host.offThreadSurface {
					t.Fatalf("opening w2 after abandoned executor must be orphaned with no inline surface: surf=%v state=%d offThread=%v",
						w2.host.surface, w2.host.surfaceState, w2.host.offThreadSurface)
				}
				wins[1].mu.Lock()
				w2OffHist := slices.Clone(wins[1].offThreadHistory)
				wins[1].mu.Unlock()
				gpuBE.mu.Lock()
				newSurfCalls := gpuBE.newSurfCalls
				w1AbandonCnt := gpuBE.surfaces[0].abandonCnt
				w1CloseCnt := gpuBE.surfaces[0].closeCnt
				gpuBE.mu.Unlock()
				if !slices.Equal(w2OffHist, []bool{true}) || newSurfCalls != 1 || w1AbandonCnt != 1 || w1CloseCnt != 0 {
					t.Fatalf("orphan opening reconcile mismatch: offHist=%v newSurf=%d w1Abandon=%d w1Close=%d",
						w2OffHist, newSurfCalls, w1AbandonCnt, w1CloseCnt)
				}
				close(renderRelease)
				select {
				case <-oldExec.done:
				case <-time.After(time.Second):
					t.Fatal("abandoned render thread did not exit after release")
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatformWithMode: %v", err)
			}
		})
	})

	t.Run("occluded_probe_reentrant_fallback_sync_resize_presents_same_frame", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 1 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div().Style(NewStyle().Width(120).Height(80).Build()))
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			wins[0].h.Frame(platform.FrameInfo{})
			plat.drainUntil(t, time.Second, func() bool { return w1.host.presentedFrames >= 1 })

			presentedBefore := w1.host.presentedFrames
			var triggered atomic.Bool
			var w2Err error
			wins[0].onOccluded = func() bool {
				if triggered.CompareAndSwap(false, true) {
					_, w2Err = a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div())
				}
				return false
			}
			w1.host.presentDirty |= presentDirtyFrame
			wins[0].h.Frame(platform.FrameInfo{SyncResize: true})
			wins[0].onOccluded = nil

			if w2Err != nil || !triggered.Load() {
				t.Fatalf("isOccluded fallback trigger failed: triggered=%v err=%v", triggered.Load(), w2Err)
			}
			if w1.host.surface == nil || w1.host.surfaceState != realSurfaceReady || w1.host.presentedFrames != presentedBefore+1 {
				t.Fatalf("SyncResize frame was not presented inline after isOccluded fallback: surf=%v state=%d presented=%d->%d",
					w1.host.surface, w1.host.surfaceState, presentedBefore, w1.host.presentedFrames)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("prepare_present_reentrant_fallback_sync_resize_presents_same_frame", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 1 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div().Style(NewStyle().Width(120).Height(80).Build()))
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			wins[0].h.Frame(platform.FrameInfo{})
			plat.drainUntil(t, time.Second, func() bool { return w1.host.presentedFrames >= 1 })

			presentedBefore := w1.host.presentedFrames
			var triggered atomic.Bool
			var w2Err error
			var returnedUnpresented atomic.Int32
			wins[0].preparePresentFn = func() platform.PresentationFrame {
				if triggered.CompareAndSwap(false, true) {
					_, w2Err = a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div())
				}
				return sharedThreadedPresFrame
			}
			wins[0].completePresentFn = func(_ platform.PresentationFrame, presented bool) {
				if !presented {
					returnedUnpresented.Add(1)
				}
			}

			w1.host.presentDirty |= presentDirtyFrame
			wins[0].h.Frame(platform.FrameInfo{SyncResize: true})
			wins[0].preparePresentFn = nil

			if w2Err != nil || !triggered.Load() {
				t.Fatalf("PreparePresent fallback trigger failed: triggered=%v err=%v", triggered.Load(), w2Err)
			}
			if returnedUnpresented.Load() != 1 {
				t.Fatalf("PreparePresent frame was not returned via CompletePresent(false) before inline retry: %d", returnedUnpresented.Load())
			}
			if w1.host.surface == nil || w1.host.surfaceState != realSurfaceReady || w1.host.presentedFrames != presentedBefore+1 {
				t.Fatalf("SyncResize frame was not presented inline after PreparePresent fallback: surf=%v state=%d presented=%d->%d",
					w1.host.surface, w1.host.surfaceState, presentedBefore, w1.host.presentedFrames)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("prepare_present_nil_reentrant_fallback_sync_resize_presents_same_frame", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 1 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div().Style(NewStyle().Width(120).Height(80).Build()))
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			wins[0].h.Frame(platform.FrameInfo{})
			plat.drainUntil(t, time.Second, func() bool { return w1.host.presentedFrames >= 1 })

			presentedBefore := w1.host.presentedFrames
			var triggered atomic.Bool
			var w2Err error
			wins[0].preparePresentFn = func() platform.PresentationFrame {
				if triggered.CompareAndSwap(false, true) {
					_, w2Err = a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div())
					return nil
				}
				return sharedThreadedPresFrame
			}

			w1.host.presentDirty |= presentDirtyFrame
			wins[0].h.Frame(platform.FrameInfo{SyncResize: true})
			wins[0].preparePresentFn = nil

			if w2Err != nil || !triggered.Load() {
				t.Fatalf("PreparePresent nil fallback trigger failed: triggered=%v err=%v", triggered.Load(), w2Err)
			}
			if w1.host.surface == nil || w1.host.surfaceState != realSurfaceReady || w1.host.presentedFrames != presentedBefore+1 {
				t.Fatalf("SyncResize frame was not presented inline after PreparePresent()==nil fallback: surf=%v state=%d presented=%d->%d",
					w1.host.surface, w1.host.surfaceState, presentedBefore, w1.host.presentedFrames)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("prepare_present_reentrant_fallback_occluded_skips_inline_retry", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 1 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div().Style(NewStyle().Width(120).Height(80).Build()))
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			wins[0].h.Frame(platform.FrameInfo{})
			plat.drainUntil(t, time.Second, func() bool { return w1.host.presentedFrames >= 1 })

			presentedBefore := w1.host.presentedFrames
			var triggered atomic.Bool
			var w2Err error
			wins[0].preparePresentFn = func() platform.PresentationFrame {
				if triggered.CompareAndSwap(false, true) {
					_, w2Err = a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div())
					wins[0].occluded = true
					return nil
				}
				return sharedThreadedPresFrame
			}

			w1.host.presentDirty |= presentDirtyFrame
			wins[0].h.Frame(platform.FrameInfo{SyncResize: true})
			wins[0].preparePresentFn = nil

			if w2Err != nil || !triggered.Load() {
				t.Fatalf("PreparePresent occluded fallback trigger failed: triggered=%v err=%v", triggered.Load(), w2Err)
			}
			if w1.host.surface != nil || w1.host.surfaceState != realSurfaceNone || w1.host.presentedFrames != presentedBefore {
				t.Fatalf("occluded window must skip inline retry: surf=%v state=%d presented=%d->%d",
					w1.host.surface, w1.host.surfaceState, presentedBefore, w1.host.presentedFrames)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("opening_window_sibling_stop_drain_preserves_surface_ready_and_surface_create_failed", func(t *testing.T) {
		t.Run("preserves_surface_ready", func(t *testing.T) {
			plat := newThreadedFakePlatform()
			var wins []*threadedFakeWindow
			w2SurfCreated := make(chan struct{})
			gpuBE := &threadedFakeGPUBackend{
				onNewSurface: func(seq int, _ *threadedFakeSurface) error {
					if seq == 2 {
						select {
						case <-w2SurfCreated:
						default:
							close(w2SurfCreated)
						}
					}
					return nil
				},
			}

			app := NewApp()
			err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw := newThreadedTestWindow(plat, opts, h)
					wins = append(wins, fw)
					return fw, nil
				}
				w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				if werr != nil {
					return werr
				}
				plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
				exec := requireThreadedExec(t, a.host.Load())
				wins[0].holdDestroyNil = true

				var closedSibling atomic.Bool
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw := newThreadedTestWindow(plat, opts, h)
					wins = append(wins, fw)
					return &geometryThreadedFakeWindow{
						threadedFakeWindow: fw,
						onState: func() {
							if !closedSibling.CompareAndSwap(false, true) {
								return
							}
							select {
							case <-w2SurfCreated:
							case <-time.After(time.Second):
								t.Fatal("timed out waiting for w2 surface creation")
							}
							deadline := time.Now().Add(time.Second)
							hasReady := false
							for time.Now().Before(deadline) {
								exec.mu.Lock()
								for _, r := range exec.receipts {
									if r.kind == receiptSurfaceReady {
										hasReady = true
										break
									}
								}
								exec.mu.Unlock()
								if hasReady {
									break
								}
								time.Sleep(time.Millisecond)
							}
							if !hasReady {
								t.Fatal("timed out waiting for receiptSurfaceReady in exec.receipts")
							}
							// Closing sibling w1 synchronously drains exec.receipts while w2 is still realWinOpening.
							w1.Close()
						},
					}, nil
				}

				w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				if werr != nil {
					return werr
				}
				if !closedSibling.Load() {
					t.Fatal("sibling stopWindowBounded did not run during w2 opening")
				}
				if w2.host.surfaceState != realSurfaceReady {
					t.Fatalf("w2 surfaceState = %d after sibling stop drain during opening, want realSurfaceReady(%d)",
						w2.host.surfaceState, realSurfaceReady)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatformWithMode: %v", err)
			}
		})

		t.Run("preserves_surface_create_failed_and_commits_on_open", func(t *testing.T) {
			plat := newThreadedFakePlatform()
			var wins []*threadedFakeWindow
			createErr := webgpu.WrapStage(webgpu.StageSurface, errors.New("opening-surface-create-boom"))
			w2Failed := make(chan struct{})
			gpuBE := &threadedFakeGPUBackend{
				onNewSurface: func(seq int, _ *threadedFakeSurface) error {
					if seq == 2 {
						defer func() {
							select {
							case <-w2Failed:
							default:
								close(w2Failed)
							}
						}()
						return createErr
					}
					return nil
				},
			}

			var reportedErrs []error
			app := NewApp()
			app.OnError(func(err error) { reportedErrs = append(reportedErrs, err) })
			err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw := newThreadedTestWindow(plat, opts, h)
					wins = append(wins, fw)
					return fw, nil
				}
				w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				if werr != nil {
					return werr
				}
				plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
				h := a.host.Load()
				exec := requireThreadedExec(t, h)
				wins[0].holdDestroyNil = true

				var closedSibling atomic.Bool
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw := newThreadedTestWindow(plat, opts, h)
					wins = append(wins, fw)
					return &geometryThreadedFakeWindow{
						threadedFakeWindow: fw,
						onState: func() {
							if !closedSibling.CompareAndSwap(false, true) {
								return
							}
							select {
							case <-w2Failed:
							case <-time.After(time.Second):
								t.Fatal("timed out waiting for w2 surface create failure")
							}
							deadline := time.Now().Add(time.Second)
							hasFail := false
							for time.Now().Before(deadline) {
								exec.mu.Lock()
								for _, r := range exec.receipts {
									if r.kind == receiptSurfaceCreateFailed {
										hasFail = true
										break
									}
								}
								exec.mu.Unlock()
								if hasFail {
									break
								}
								time.Sleep(time.Millisecond)
							}
							if !hasFail {
								t.Fatal("timed out waiting for receiptSurfaceCreateFailed in exec.receipts")
							}
							w1.Close()
						},
					}, nil
				}

				if _, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div()); werr != nil {
					return werr
				}
				if !h.fatalBarrier {
					t.Fatal("Phase A dropped receiptSurfaceCreateFailed during realWinOpening")
				}
				plat.drainUntil(t, time.Second, func() bool { return h.isStopping() })
				return nil
			})
			if !errors.Is(err, createErr) {
				t.Fatalf("runWithPlatformWithMode err = %v, want %v", err, createErr)
			}
			if len(reportedErrs) == 0 || !errors.Is(reportedErrs[0], createErr) {
				t.Fatalf("OnError = %v, want %v", reportedErrs, createErr)
			}
		})

		t.Run("aborted_opening_drops_staged_surface_create_failed_in_phase_b", func(t *testing.T) {
			plat := newThreadedFakePlatform()
			var wins []*threadedFakeWindow
			createErr := webgpu.WrapStage(webgpu.StageSurface, errors.New("aborted-opening-surface-boom"))
			w2Failed := make(chan struct{})
			gpuBE := &threadedFakeGPUBackend{
				onNewSurface: func(seq int, _ *threadedFakeSurface) error {
					if seq == 2 {
						defer func() {
							select {
							case <-w2Failed:
							default:
								close(w2Failed)
							}
						}()
						return createErr
					}
					return nil
				},
			}

			app := NewApp()
			err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw := newThreadedTestWindow(plat, opts, h)
					wins = append(wins, fw)
					return fw, nil
				}
				w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				if werr != nil {
					return werr
				}
				plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
				h := a.host.Load()
				exec := requireThreadedExec(t, h)
				wins[0].holdDestroyNil = true

				var closedSibling atomic.Bool
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw := newThreadedTestWindow(plat, opts, h)
					wins = append(wins, fw)
					return &geometryThreadedFakeWindow{
						threadedFakeWindow: fw,
						onState: func() {
							if !closedSibling.CompareAndSwap(false, true) {
								return
							}
							select {
							case <-w2Failed:
							case <-time.After(time.Second):
								t.Fatal("timed out waiting for w2 surface create failure")
							}
							deadline := time.Now().Add(time.Second)
							hasFail := false
							for time.Now().Before(deadline) {
								exec.mu.Lock()
								for _, r := range exec.receipts {
									if r.kind == receiptSurfaceCreateFailed {
										hasFail = true
										break
									}
								}
								exec.mu.Unlock()
								if hasFail {
									break
								}
								time.Sleep(time.Millisecond)
							}
							if !hasFail {
								t.Fatal("timed out waiting for receiptSurfaceCreateFailed in exec.receipts")
							}
							w1.Close()
							// Abort w2 during opening so Phase B must ignore its StageSurface fatal.
							fw.h.Closed()
						},
					}, nil
				}

				_, werr = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				if !errors.Is(werr, errWindowClosedDuringOpen) {
					t.Fatalf("aborted OpenWindow err = %v, want errWindowClosedDuringOpen", werr)
				}
				plat.drainPosts()
				if h.isStopping() || h.fatalBarrier {
					t.Fatalf("aborted opening window StageSurface error escalated in Phase B: stopping=%v barrier=%v",
						h.isStopping(), h.fatalBarrier)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatformWithMode: %v", err)
			}
		})
	})

	t.Run("orphan_surface_abandon_reentrant_open_preserves_new_inline_window_and_isolates_panic", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			oldExec := requireThreadedExec(t, a.host.Load())
			oldExec.stopWindowTimeout = 10 * time.Millisecond

			// Block render thread on w1 so closing w1 times out and runs orphanThreadedExecutor.
			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered
			wins[0].holdDestroyNil = true

			var wNew *Window
			var wNewErr error
			var openedInAbandon atomic.Bool
			var abandonCalls atomic.Int32
			onSurfAbandon := func() {
				abandonCalls.Add(1)
				if openedInAbandon.CompareAndSwap(false, true) {
					wNew, wNewErr = a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div())
					panic("surface-abandon-boom")
				}
			}
			gpuBE.surfaces[0].onAbandon = onSurfAbandon
			gpuBE.surfaces[1].onAbandon = onSurfAbandon

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				w1.Close()
			}()
			if recovered != "surface-abandon-boom" {
				t.Fatalf("orphanThreadedExecutor lost Abandon() panic: got %v", recovered)
			}
			if wNewErr != nil || wNew == nil {
				t.Fatalf("reentrant OpenWindow inside Abandon() failed: win=%v err=%v", wNew, wNewErr)
			}
			if abandonCalls.Load() != 2 {
				t.Fatalf("first Abandon() panic skipped sibling surface Abandon(): calls=%d, want 2", abandonCalls.Load())
			}
			if wNew.host.surface == nil || wNew.host.surfaceState != realSurfaceReady {
				t.Fatalf("new inline window opened inside Abandon() was corrupted: surf=%v state=%d",
					wNew.host.surface, wNew.host.surfaceState)
			}
			if w2.host.surfaceState != realSurfaceOrphaned {
				t.Fatalf("pre-existing sibling w2 surfaceState = %d, want realSurfaceOrphaned", w2.host.surfaceState)
			}
			close(renderRelease)
			select {
			case <-oldExec.done:
			case <-time.After(time.Second):
				t.Fatal("abandoned render thread did not exit after release")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("orphan_external_platform_panics_preserve_inline_state_and_run_all_cleanup", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			h := a.host.Load()
			oldExec := requireThreadedExec(t, h)
			oldExec.stopWindowTimeout = 10 * time.Millisecond
			sig := plat.lastSignal()
			epochBefore := h.deviceEpoch

			wins[1].h.Frame(platform.FrameInfo{})
			plat.drainUntil(t, time.Second, func() bool { return w2.host.presentedFrames >= 1 })

			// Block render thread on w1 and queue an async screenshot so cancelAllPendingShots is exercised too.
			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered
			wins[0].holdDestroyNil = true
			var shotCanceled atomic.Bool
			w2.screenshotRealWindowForAgent(false, func(_ *image.RGBA, aerr *corebridge.AgentError) {
				if aerr != nil {
					shotCanceled.Store(true)
				}
			})

			var abandonCalls atomic.Int32
			gpuBE.surfaces[0].onAbandon = func() { abandonCalls.Add(1) }
			gpuBE.surfaces[1].onAbandon = func() { abandonCalls.Add(1) }
			var sawInlineInMarkAbandoned atomic.Bool
			plat.onMarkAbandoned = func() {
				if !h.executor().isThreadedActive() && h.deviceEpoch > epochBefore && w2.host.surfaceState == realSurfaceOrphaned {
					sawInlineInMarkAbandoned.Store(true)
				}
				panic("mark-abandoned-boom")
			}
			var sigPanicOnce atomic.Bool
			sig.setSignalHooks(func() {
				if a.isSameGoroutineAsCreator() && sigPanicOnce.CompareAndSwap(false, true) {
					panic("signal-wake-boom")
				}
			}, nil)

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				w1.Close()
			}()
			sig.setSignalHooks(nil, nil)
			plat.onMarkAbandoned = nil

			if recovered != "mark-abandoned-boom" {
				t.Fatalf("orphanThreadedExecutor lost first external panic: got %v", recovered)
			}
			if !sawInlineInMarkAbandoned.Load() {
				t.Fatal("pure-memory orphan/inline transitions were not committed before MarkRenderThreadAbandoned()")
			}
			if !oldExec.isDestroyAbandoned() || h.executor().isThreadedActive() || h.syncWaitDepth != 0 {
				t.Fatalf("post-panic orphan state torn: abandoned=%v threadedActive=%v syncWaitDepth=%d",
					oldExec.isDestroyAbandoned(), h.executor().isThreadedActive(), h.syncWaitDepth)
			}
			if abandonCalls.Load() != 2 || !shotCanceled.Load() {
				t.Fatalf("external platform panic skipped downstream teardown: abandonCalls=%d shotCanceled=%v",
					abandonCalls.Load(), shotCanceled.Load())
			}
			close(renderRelease)
			select {
			case <-oldExec.done:
			case <-time.After(time.Second):
				t.Fatal("abandoned render thread did not exit after release")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("stop_window_bounded_wait_panic_after_slot_closed_skips_orphan", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			h := a.host.Load()
			exec := requireThreadedExec(t, h)
			sig := plat.lastSignal()

			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered
			wins[0].holdDestroyNil = true

			var triggered atomic.Bool
			sig.onWait = func() {
				if !triggered.CompareAndSwap(false, true) {
					return
				}
				close(renderRelease)
				deadline := time.Now().Add(time.Second)
				slotGone := false
				for time.Now().Before(deadline) {
					exec.mu.Lock()
					cur := exec.slots[w1.host]
					slotGone = cur == nil || cur.state == slotStateClosed
					exec.mu.Unlock()
					if slotGone {
						break
					}
					time.Sleep(time.Millisecond)
				}
				if !slotGone {
					t.Fatal("timed out waiting for render thread to close w1 slot before wait panic")
				}
				panic("wait-after-slot-closed-boom")
			}

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				w1.Close()
			}()
			sig.onWait = nil

			if recovered != "wait-after-slot-closed-boom" {
				t.Fatalf("stopWindowBounded lost wait panic: got %v", recovered)
			}
			if exec.isDestroyAbandoned() || plat.abandonedCalls.Load() != 0 || !h.executor().isThreadedActive() {
				t.Fatalf("wait panic after slot closed falsely orphaned executor: abandoned=%v calls=%d threadedActive=%v",
					exec.isDestroyAbandoned(), plat.abandonedCalls.Load(), h.executor().isThreadedActive())
			}
			if w2.host.surfaceState != realSurfaceReady || h.syncWaitDepth != 0 {
				t.Fatalf("sibling w2 or syncWaitDepth corrupted: w2State=%d syncWaitDepth=%d",
					w2.host.surfaceState, h.syncWaitDepth)
			}
			wins[0].mu.Lock()
			w1OffHist := slices.Clone(wins[0].offThreadHistory)
			wins[0].mu.Unlock()
			if !slices.Equal(w1OffHist, []bool{true, false}) {
				t.Fatalf("closed w1 SetOffThreadSurface history = %v, want [true false]", w1OffHist)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("orphan_stale_executor_does_not_corrupt_inline_host_or_inline_windows", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 2 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			h := a.host.Load()
			oldExec := requireThreadedExec(t, h)

			// Switch cleanly to inline via w3 and recreate inline surfaces on w1/w2.
			w3, werr := a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div())
			if werr != nil {
				return werr
			}
			wins[0].h.Frame(platform.FrameInfo{})
			wins[1].h.Frame(platform.FrameInfo{})
			if w1.host.surface == nil || w2.host.surface == nil || w3.host.surface == nil {
				t.Fatalf("inline surfaces not created: w1=%v w2=%v w3=%v", w1.host.surface, w2.host.surface, w3.host.surface)
			}

			// Re-attach a stale slot entry on oldExec while h.exec is already inline, then call orphanThreadedExecutor.
			oldExec.mu.Lock()
			oldExec.slots[w1.host] = &renderWindowSlot{wh: w1.host, state: slotStateLive}
			oldExec.mu.Unlock()
			epochBefore := h.deviceEpoch
			h.fatalBarrier = true

			h.orphanThreadedExecutor(oldExec, "stale-old-exec-orphan")

			if h.deviceEpoch != epochBefore || !h.fatalBarrier {
				t.Fatalf("stale orphanThreadedExecutor mutated inline host state: epoch=%d->%d fatalBarrier=%v",
					epochBefore, h.deviceEpoch, h.fatalBarrier)
			}
			for i, w := range []*Window{w1, w2, w3} {
				if w.host.surface == nil || w.host.surfaceState != realSurfaceReady {
					t.Fatalf("inline window %d corrupted by stale orphanThreadedExecutor: surf=%v state=%d",
						i, w.host.surface, w.host.surfaceState)
				}
			}
			h.fatalBarrier = false
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("fallback_shutdown_wait_panic_still_orphans_and_propagates", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 1 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			h := a.host.Load()
			oldExec := requireThreadedExec(t, h)
			sig := plat.lastSignal()

			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered

			var panicked atomic.Bool
			sig.onWait = func() {
				if panicked.CompareAndSwap(false, true) {
					panic("fallback-shutdown-wait-boom")
				}
			}

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				_, _ = a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div())
			}()
			sig.onWait = nil

			if recovered != "fallback-shutdown-wait-boom" {
				t.Fatalf("fallbackToInline lost shutdown wait panic: got %v", recovered)
			}
			if !oldExec.isDestroyAbandoned() || h.executor().isThreadedActive() || w1.host.surfaceState != realSurfaceOrphaned || h.syncWaitDepth != 0 {
				t.Fatalf("fallback shutdown wait panic did not orphan cleanly: abandoned=%v threadedActive=%v w1State=%d syncWaitDepth=%d",
					oldExec.isDestroyAbandoned(), h.executor().isThreadedActive(), w1.host.surfaceState, h.syncWaitDepth)
			}
			close(renderRelease)
			select {
			case <-oldExec.done:
			case <-time.After(time.Second):
				t.Fatal("abandoned render thread did not exit after release")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("fallback_shutdown_wait_panic_after_rt_stopped_completes_inline_switch", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 1 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			h := a.host.Load()
			oldExec := requireThreadedExec(t, h)
			sig := plat.lastSignal()

			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered

			var triggered atomic.Bool
			sig.onWait = func() {
				if !triggered.CompareAndSwap(false, true) {
					return
				}
				close(renderRelease)
				select {
				case <-oldExec.done:
				case <-time.After(time.Second):
					t.Fatal("timed out waiting for render thread stop before wait panic")
				}
				panic("fallback-wait-after-stopped-boom")
			}

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				_, _ = a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div())
			}()
			sig.onWait = nil

			if recovered != "fallback-wait-after-stopped-boom" {
				t.Fatalf("fallbackToInline lost post-stop wait panic: got %v", recovered)
			}
			if oldExec.isDestroyAbandoned() || h.executor().isThreadedActive() || w1.host.surfaceState != realSurfaceNone || h.syncWaitDepth != 0 {
				t.Fatalf("post-stop fallback wait panic mishandled switch: abandoned=%v threadedActive=%v w1State=%d syncWaitDepth=%d",
					oldExec.isDestroyAbandoned(), h.executor().isThreadedActive(), w1.host.surfaceState, h.syncWaitDepth)
			}
			wins[0].mu.Lock()
			w1OffHist := slices.Clone(wins[0].offThreadHistory)
			wins[0].mu.Unlock()
			if !slices.Equal(w1OffHist, []bool{true, false}) {
				t.Fatalf("w1 offThreadHistory after post-stop fallback wait panic = %v, want [true false]", w1OffHist)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("shutdown_sync_wait_panic_still_completes_abandon_and_close_app", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			h := a.host.Load()
			oldExec := requireThreadedExec(t, h)
			sig := plat.lastSignal()

			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered

			var waitPanicked atomic.Bool
			sig.onWait = func() {
				if waitPanicked.CompareAndSwap(false, true) {
					panic("shutdown-sync-wait-boom")
				}
			}
			plat.onMarkAbandoned = func() {
				panic("shutdown-mark-abandoned-secondary-boom")
			}

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				h.shutdownSync()
			}()
			sig.onWait = nil
			plat.onMarkAbandoned = nil

			if recovered != "shutdown-sync-wait-boom" {
				t.Fatalf("shutdownSync lost primary wait panic: got %v", recovered)
			}
			if !oldExec.isDestroyAbandoned() || h.exec.impl != nil || h.stopPhaseValue() != hostStopped || a.lifeState != appClosed || h.syncWaitDepth != 0 {
				t.Fatalf("shutdownSync left incomplete teardown after wait panic: abandoned=%v exec=%v stopPhase=%d lifeState=%d syncWaitDepth=%d",
					oldExec.isDestroyAbandoned(), h.exec.impl, h.stopPhaseValue(), a.lifeState, h.syncWaitDepth)
			}
			close(renderRelease)
			select {
			case <-oldExec.done:
			case <-time.After(time.Second):
				t.Fatal("abandoned render thread did not exit after release")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("finalize_stopped_signal_panics_still_complete_shutdown_and_fallback", func(t *testing.T) {
		t.Run("shutdown_sync_signal_close_panic", func(t *testing.T) {
			plat := newThreadedFakePlatform()
			var wins []*threadedFakeWindow
			plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw := newThreadedTestWindow(plat, opts, h)
				wins = append(wins, fw)
				return fw, nil
			}
			gpuBE := &threadedFakeGPUBackend{}

			app := NewApp()
			err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
				w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				if werr != nil {
					return werr
				}
				plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
				h := a.host.Load()
				oldExec := requireThreadedExec(t, h)
				sig := plat.lastSignal()

				// Stop render thread directly so shutdownBounded takes the rtStopped fast path
				// (leaving sigCloseOnce unconsumed for finalizeStopped to execute closeSignalOnce).
				oldExec.mu.Lock()
				oldExec.runState = rtStopping
				oldExec.cond.Broadcast()
				oldExec.mu.Unlock()
				select {
				case <-oldExec.done:
				case <-time.After(time.Second):
					t.Fatal("render thread did not reach rtStopped")
				}

				var pendingShotCanceled atomic.Bool
				h.pendingEffects = append(h.pendingEffects, renderEffect{
					kind: effectScreenshotDone,
					ticket: &pendingScreenshot{
						done: func(_ *image.RGBA, aerr *corebridge.AgentError) {
							if aerr != nil {
								pendingShotCanceled.Store(true)
							}
						},
					},
				})
				sig.setSignalHooks(nil, func() {
					panic("finalize-signal-close-boom")
				})

				var recovered any
				func() {
					defer func() { recovered = recover() }()
					h.shutdownSync()
				}()
				sig.setSignalHooks(nil, nil)

				if recovered != "finalize-signal-close-boom" {
					t.Fatalf("shutdownSync lost finalizeStopped closeSignalOnce panic: got %v", recovered)
				}
				if !pendingShotCanceled.Load() || plat.flushDestroyCnt.Load() != 1 || a.lifeState != appClosed || h.stopPhaseValue() != hostStopped {
					t.Fatalf("finalizeStopped closeSignalOnce panic skipped shutdown steps: shotCanceled=%v flushDestroy=%d lifeState=%d stopPhase=%d",
						pendingShotCanceled.Load(), plat.flushDestroyCnt.Load(), a.lifeState, h.stopPhaseValue())
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatformWithMode: %v", err)
			}
		})

		t.Run("nested_fallback_signal_wake_panic", func(t *testing.T) {
			plat := newThreadedFakePlatform()
			var wins []*threadedFakeWindow
			plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw := newThreadedTestWindow(plat, opts, h)
				wins = append(wins, fw)
				return fw, nil
			}
			gpuBE := &threadedFakeGPUBackend{}

			app := NewApp()
			err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
				w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				if werr != nil {
					return werr
				}
				plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
				wins[0].h.Frame(platform.FrameInfo{})
				plat.drainUntil(t, time.Second, func() bool { return w1.host.presentedFrames >= 1 })
				h := a.host.Load()
				oldExec := requireThreadedExec(t, h)
				sig := plat.lastSignal()

				// Simulate an active outer wait on oldExec so finalizeStopped takes the uiWaitDepth > 0
				// signalWake() branch and isolates a secondary NativeSignal.Signal() panic without
				// overwriting the primary cancelAllPendingShots panic.
				oldExec.mu.Lock()
				oldExec.runState = rtStopping
				oldExec.cond.Broadcast()
				oldExec.mu.Unlock()
				select {
				case <-oldExec.done:
				case <-time.After(time.Second):
					t.Fatal("render thread did not reach rtStopped")
				}

				oldExec.mu.Lock()
				oldExec.pendingShots = append(oldExec.pendingShots, &pendingScreenshot{
					sceneSlot: -1,
					done: func(*image.RGBA, *corebridge.AgentError) {
						panic("finalize-shot-cancel-first-boom")
					},
				})
				oldExec.mu.Unlock()

				oldExec.uiWaitDepth = 1
				var wokeW1 atomic.Bool
				var wakePanicked atomic.Bool
				wins[0].onRequestFrame = func() { wokeW1.Store(true) }
				sig.setSignalHooks(func() {
					if a.isSameGoroutineAsCreator() {
						wakePanicked.Store(true)
						panic("finalize-signal-wake-boom")
					}
				}, nil)

				var recovered any
				func() {
					defer func() { recovered = recover() }()
					h.fallbackToInline()
				}()
				sig.setSignalHooks(nil, nil)
				wins[0].onRequestFrame = nil
				oldExec.uiWaitDepth = 0
				oldExec.closeSignalOnce()

				if !wakePanicked.Load() {
					t.Fatal("finalizeStopped did not invoke signalWake() hook")
				}
				if recovered != "finalize-shot-cancel-first-boom" {
					t.Fatalf("fallbackToInline primary panic overwritten or lost: got %v, want finalize-shot-cancel-first-boom", recovered)
				}
				if h.executor().isThreadedActive() || !wokeW1.Load() {
					t.Fatalf("finalizeStopped signalWake panic broke fallback completion: threadedActive=%v wokeW1=%v",
						h.executor().isThreadedActive(), wokeW1.Load())
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatformWithMode: %v", err)
			}
		})
	})

	t.Run("render_loop_exit_defer_isolates_signal_and_wake_panics", func(t *testing.T) {
		t.Run("normal_exit_signal_and_post_panics", func(t *testing.T) {
			plat := newThreadedFakePlatform()
			var wins []*threadedFakeWindow
			plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw := newThreadedTestWindow(plat, opts, h)
				wins = append(wins, fw)
				return fw, nil
			}
			var inExitDefer atomic.Bool
			gpuBE := &threadedFakeGPUBackend{
				onClose: func() {
					inExitDefer.Store(true)
				},
			}

			app := NewApp()
			err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
				w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				if werr != nil {
					return werr
				}
				plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
				h := a.host.Load()
				oldExec := requireThreadedExec(t, h)
				sig := plat.lastSignal()

				var sigPanicked, postPanicked atomic.Bool
				sig.setSignalHooks(func() {
					if !a.isSameGoroutineAsCreator() && inExitDefer.Load() && sigPanicked.CompareAndSwap(false, true) {
						panic("loop-exit-signal-boom")
					}
				}, nil)
				plat.onPost = func() {
					if !a.isSameGoroutineAsCreator() && inExitDefer.Load() && postPanicked.CompareAndSwap(false, true) {
						panic("loop-exit-post-boom")
					}
				}

				stopped, stopPanic := oldExec.shutdownBounded(h, time.Second)
				sig.setSignalHooks(nil, nil)
				plat.onPost = nil

				if !stopped || stopPanic != nil {
					t.Fatalf("shutdownBounded = (%v, %v), want (true, nil)", stopped, stopPanic)
				}
				if !sigPanicked.Load() || !postPanicked.Load() {
					t.Fatalf("loop exit hooks did not trigger: sigPanicked=%v postPanicked=%v",
						sigPanicked.Load(), postPanicked.Load())
				}
				select {
				case <-oldExec.done:
				default:
					t.Fatal("render thread done channel was not closed after exit defer panics")
				}
				deadline := time.Now().Add(time.Second)
				loopDone := false
				for time.Now().Before(deadline) {
					oldExec.mu.Lock()
					loopDone = oldExec.signalLoopDone
					oldExec.mu.Unlock()
					if loopDone {
						break
					}
					time.Sleep(time.Millisecond)
				}
				if !loopDone {
					t.Fatal("render thread signalLoopDone was not set after exit defer panics")
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatformWithMode: %v", err)
			}
		})

		t.Run("abandoned_exit_signal_close_panic", func(t *testing.T) {
			plat := newThreadedFakePlatform()
			var wins []*threadedFakeWindow
			plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw := newThreadedTestWindow(plat, opts, h)
				wins = append(wins, fw)
				return fw, nil
			}
			renderEntered := make(chan struct{})
			renderRelease := make(chan struct{})
			gpuBE := &threadedFakeGPUBackend{
				onNewSurface: func(seq int, s *threadedFakeSurface) error {
					if seq == 1 {
						s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
							select {
							case <-renderEntered:
							default:
								close(renderEntered)
							}
							<-renderRelease
							return nil
						}
					}
					return nil
				},
			}

			app := NewApp()
			err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
				w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
				if werr != nil {
					return werr
				}
				plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
				h := a.host.Load()
				oldExec := requireThreadedExec(t, h)
				sig := plat.lastSignal()

				wins[0].h.Frame(platform.FrameInfo{})
				<-renderEntered

				// Abandon with uiWaitDepth == 0 while render thread is still blocked so
				// canCloseSig && !loopDone hands final closeSignalOnce() to loop() exit defer.
				h.orphanThreadedExecutor(oldExec, "abandoned-before-render-exit")

				var sigPanicked, closePanicked atomic.Bool
				sig.setSignalHooks(func() {
					if !a.isSameGoroutineAsCreator() && sigPanicked.CompareAndSwap(false, true) {
						panic("abandoned-loop-signal-boom")
					}
				}, func() {
					if !a.isSameGoroutineAsCreator() && closePanicked.CompareAndSwap(false, true) {
						panic("abandoned-loop-close-boom")
					}
				})

				close(renderRelease)
				select {
				case <-oldExec.done:
				case <-time.After(time.Second):
					t.Fatal("abandoned render thread did not close done channel")
				}
				deadline := time.Now().Add(time.Second)
				loopDone := false
				for time.Now().Before(deadline) {
					oldExec.mu.Lock()
					loopDone = oldExec.signalLoopDone
					oldExec.mu.Unlock()
					if loopDone && closePanicked.Load() {
						break
					}
					time.Sleep(time.Millisecond)
				}
				sig.setSignalHooks(nil, nil)

				if !loopDone || !sigPanicked.Load() || !closePanicked.Load() || sig.closeCalls.Load() != 1 {
					t.Fatalf("abandoned render loop exit defer did not isolate signal/close panics: loopDone=%v sigPanic=%v closePanic=%v closeCalls=%d",
						loopDone, sigPanicked.Load(), closePanicked.Load(), sig.closeCalls.Load())
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatformWithMode: %v", err)
			}
		})
	})

	t.Run("reset_off_thread_reentrant_close_and_open_preserves_siblings_and_new_inline_window", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 2 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})

			var wNew *Window
			var wNewErr error
			var wNewSurf renderSurface
			wins[0].onSetOffThread = func(active bool) {
				if active {
					return
				}
				// Mutate h.app.windows mid-reset by closing w1 and opening a fresh inline window.
				w1.Close()
				wNew, wNewErr = a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div())
				if wNew != nil && wNew.host != nil {
					wNewSurf = wNew.host.surface
				}
			}

			w2.host.frameRequested = false
			_, werr = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			if wNewErr != nil || wNew == nil || wNewSurf == nil {
				t.Fatalf("inline window opened during off-thread reset failed: win=%v err=%v surf=%v", wNew, wNewErr, wNewSurf)
			}
			if wNew.host.surface != wNewSurf || wNew.host.surfaceState != realSurfaceReady {
				t.Fatalf("resetOpenWindowsForInlineFallback wiped newly opened inline window: surf=%v (want %v) state=%d",
					wNew.host.surface, wNewSurf, wNew.host.surfaceState)
			}
			if w2.host.surfaceState != realSurfaceNone || w2.host.offThreadSurface || !w2.host.frameRequested {
				t.Fatalf("sibling w2 was skipped after reentrant close during reset: state=%d offThread=%v frameReq=%v",
					w2.host.surfaceState, w2.host.offThreadSurface, w2.host.frameRequested)
			}
			wins[1].mu.Lock()
			w2OffHist := slices.Clone(wins[1].offThreadHistory)
			wins[1].mu.Unlock()
			if len(w2OffHist) == 0 || w2OffHist[len(w2OffHist)-1] {
				t.Fatalf("sibling w2 did not receive SetOffThreadSurface(false): history=%v", w2OffHist)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("run_frame_reentrant_fallback_presents_current_frame_inline", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			if len(wins) == 1 {
				fw.requiresInline = true
			}
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			trigger := NewState(0)
			var w2Err error
			var fallbackFired atomic.Bool
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Func(func(cx *Cx) Element {
				if trigger.Get(cx) == 1 {
					return Div(Mount(func(*InitContext) *mountHookComp {
						return &mountHookComp{
							onMount: func(*Cx) {
								if fallbackFired.CompareAndSwap(false, true) {
									// Open an inline-only window during OnMount inside p.runFrame() to trigger fallbackToInline().
									_, w2Err = a.OpenWindow(WindowOptions{Width: 100, Height: 60}, Div())
								}
							},
						}
					})).Style(NewStyle().Width(120).Height(80).Build())
				}
				return Div().Style(NewStyle().Width(120).Height(80).Build())
			}))
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			wins[0].h.Frame(platform.FrameInfo{})
			plat.drainUntil(t, time.Second, func() bool { return w1.host.presentedFrames >= 1 })

			presentedBefore := w1.host.presentedFrames
			trigger.Set(1)
			// Current frame triggers fallbackToInline during p.runFrame() and MUST immediately
			// re-read h.executor() to lazily create w1's inline surface and present in the same turn.
			wins[0].h.Frame(platform.FrameInfo{})
			if w2Err != nil {
				t.Fatalf("fallback OpenWindow inside runFrame failed: %v", w2Err)
			}
			if !fallbackFired.Load() {
				t.Fatal("build callback did not fire fallbackToInline inside runFrame")
			}
			if a.host.Load().executor().isThreadedActive() {
				t.Fatal("host did not switch to inline inside runFrame")
			}
			if w1.host.surface == nil || w1.host.surfaceState != realSurfaceReady || w1.host.presentedFrames != presentedBefore+1 {
				t.Fatalf("current frame was dropped after in-frame fallbackToInline: surf=%v state=%d presented=%d->%d",
					w1.host.surface, w1.host.surfaceState, presentedBefore, w1.host.presentedFrames)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})
}

func TestThreadedRenderReceiptWakeOrderingAndPanicSurvival(t *testing.T) {
	t.Run("in_sync_wait_defers_wake_until_safepoint_drain", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			h := a.host.Load()
			exec := requireThreadedExec(t, h)

			w1.host.frameRequested = false
			exec.mu.Lock()
			exec.receipts = append(exec.receipts, renderReceipt{
				kind:        receiptFramePresented,
				wh:          w1.host,
				submitGen:   1,
				surfaceGen:  w1.host.surfaceGen,
				deviceEpoch: h.currentDeviceEpoch(),
				presented:   false,
				err:         gpu.ErrRevoked,
			})
			exec.mu.Unlock()

			// While inSyncWait == true, drainReceipts MUST suppress immediate RequestFrame
			// and keep effectWindowWake queued in h.pendingEffects until safepoint drain.
			exec.drainReceipts(h, true)
			if w1.host.frameRequested || !h.hasPendingEffects() {
				t.Fatalf("inSyncWait did not defer retry wake: frameReq=%v hasPendingEffects=%v",
					w1.host.frameRequested, h.hasPendingEffects())
			}

			h.drainPendingEffects()
			if !w1.host.frameRequested || h.hasPendingEffects() {
				t.Fatalf("safepoint drain did not dispatch deferred retry wake: frameReq=%v hasPendingEffects=%v",
					w1.host.frameRequested, h.hasPendingEffects())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("error_barrier_orders_on_error_before_follow_up_wake", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		var order []string
		var wakeSeenDuringOnError bool
		var w1Ref *Window
		app.OnError(func(error) {
			order = append(order, "error")
			if w1Ref != nil && w1Ref.host != nil {
				wakeSeenDuringOnError = w1Ref.host.frameRequested
			}
		})
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w1Ref = w1
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			h := a.host.Load()
			exec := requireThreadedExec(t, h)

			w1.host.frameRequested = false
			wins[0].onRequestFrame = func() {
				order = append(order, "wake")
			}
			exec.mu.Lock()
			exec.receipts = append(exec.receipts,
				renderReceipt{
					kind:        receiptFramePresented,
					wh:          w1.host,
					submitGen:   1,
					surfaceGen:  w1.host.surfaceGen,
					deviceEpoch: h.currentDeviceEpoch(),
					presented:   false,
					err:         gpu.ErrSceneContent,
				},
				renderReceipt{
					kind:        receiptFramePresented,
					wh:          w1.host,
					submitGen:   2,
					surfaceGen:  w1.host.surfaceGen,
					deviceEpoch: h.currentDeviceEpoch(),
					presented:   false,
					err:         gpu.ErrRevoked,
				},
			)
			exec.mu.Unlock()

			exec.drainReceipts(h, false)
			if wakeSeenDuringOnError {
				t.Fatal("follow-up retry wake fired before pendingErrorBarrier OnError callback")
			}
			if !slices.Equal(order, []string{"error", "wake"}) {
				t.Fatalf("error-barrier delivery order = %v, want [error wake]", order)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("platform_callback_panic_preserves_staged_window_wake", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			h := a.host.Load()
			exec := requireThreadedExec(t, h)

			w2.host.frameRequested = false
			wins[0].completePresentFn = func(platform.PresentationFrame, bool) {
				panic("complete-present-boom")
			}
			exec.mu.Lock()
			exec.receipts = append(exec.receipts,
				renderReceipt{
					kind:         receiptFramePresented,
					wh:           w1.host,
					submitGen:    1,
					surfaceGen:   w1.host.surfaceGen,
					deviceEpoch:  h.currentDeviceEpoch(),
					presentCtrl:  wins[0],
					presentFrame: sharedThreadedPresFrame,
					presented:    true,
				},
				renderReceipt{
					kind:        receiptFramePresented,
					wh:          w2.host,
					submitGen:   1,
					surfaceGen:  w2.host.surfaceGen,
					deviceEpoch: h.currentDeviceEpoch(),
					presented:   false,
					err:         gpu.ErrRevoked,
				},
			)
			exec.mu.Unlock()

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				exec.drainReceipts(h, false)
			}()
			if recovered != "complete-present-boom" {
				t.Fatalf("expected CompletePresent panic, got %v", recovered)
			}
			// Staged wake for w2 must survive the platform callback panic in h.pendingEffects.
			if !h.hasPendingEffects() {
				t.Fatal("staged effectWindowWake was dropped after CompletePresent panic")
			}
			h.drainPendingEffects()
			if !w2.host.frameRequested {
				t.Fatal("follow-up drainPendingEffects did not wake w2 after CompletePresent panic")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("end_exec_wait_unwind_isolates_post_hook_panic", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			h := a.host.Load()
			exec := requireThreadedExec(t, h)

			// Seed a CompletePresent panic inside waitSyncResize's drainReceipts AND a deferred
			// UI pump wake whose plat.Post also panics; endExecWait unwind must isolate Post panic
			// via maybeEnqueueUIPumpAtSafepointSafe so the primary panic is preserved.
			h.pumpMu.Lock()
			h.pumpNeedsMore = true
			h.activeWakeToken = 0
			h.pumpMu.Unlock()
			wins[0].completePresentFn = func(platform.PresentationFrame, bool) {
				panic("primary-wait-panic")
			}
			exec.mu.Lock()
			exec.receipts = append(exec.receipts, renderReceipt{
				kind:         receiptFramePresented,
				wh:           w1.host,
				submitGen:    1,
				surfaceGen:   w1.host.surfaceGen,
				deviceEpoch:  h.currentDeviceEpoch(),
				presentCtrl:  wins[0],
				presentFrame: sharedThreadedPresFrame,
				presented:    true,
			})
			exec.mu.Unlock()
			plat.onPost = func() {
				panic("secondary-post-panic")
			}
			defer func() { plat.onPost = nil }()

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				exec.waitSyncResize(h, w1.host, 99)
			}()
			if recovered != "primary-wait-panic" {
				t.Fatalf("endExecWait unwind let secondary Post panic overwrite primary panic: got %v", recovered)
			}
			if h.syncWaitDepth != 0 {
				t.Fatalf("syncWaitDepth leaked after unwind: %d", h.syncWaitDepth)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("phase_a_skips_occlusion_probe_and_settles_leases_before_effect_dispatch", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool { return w1.host.surfaceState == realSurfaceReady })
			h := a.host.Load()
			exec := requireThreadedExec(t, h)

			// Ensure w1 has a pinned scene slot and active animation backpressure.
			sc := w1.pipeline.render.workBuffer()
			sc.Reset(120, 80, scene.Color{})
			w1.pipeline.render.swap()
			pinnedSlot, pinnedLease := w1.pipeline.render.pinPresented()
			w1.host.animBackpressured = true
			w1.pipeline.tree.anim.active = true
			defer func() { w1.pipeline.tree.anim.active = false }()

			var occCalls atomic.Int32
			wins[0].onOccluded = func() bool {
				occCalls.Add(1)
				panic("occluded-probe-in-phase-b")
			}

			var leaseSettled atomic.Int32
			exec.asyncCloses++
			h.drainReceiptBatchPhaseA([]renderReceipt{
				{
					kind:        receiptFramePresented,
					wh:          w1.host,
					submitGen:   1,
					surfaceGen:  w1.host.surfaceGen,
					deviceEpoch: h.currentDeviceEpoch(),
					presented:   false,
					err:         gpu.ErrRevoked,
				},
				{
					kind:        receiptSlotFreed,
					wh:          w1.host,
					surfaceGen:  w1.host.surfaceGen,
					deviceEpoch: h.currentDeviceEpoch(),
				},
				{
					kind:        receiptFramePresented,
					wh:          w1.host,
					submitGen:   2,
					surfaceGen:  w1.host.surfaceGen,
					deviceEpoch: h.currentDeviceEpoch(),
					sceneSlot:   pinnedSlot,
					leaseID:     pinnedLease,
					presented:   true,
				},
				{
					kind:       receiptWindowClosed,
					wh:         w1.host,
					closeLease: &closeLease{hold: func() { leaseSettled.Add(1) }, counted: true},
				},
			}, exec, false)

			// Phase A MUST be 100% infallible pure memory: zero Occluded() FFI calls,
			// r1's scene slot unpinned, r2's counted closeLease settled and asyncCloses == 0.
			if occCalls.Load() != 0 {
				t.Fatalf("Phase A called Occluded() %d times, want 0", occCalls.Load())
			}
			if w1.pipeline.render.inlineSlots[pinnedSlot].pinCount != 0 {
				t.Fatalf("r1 scene slot remained pinned after Phase A: pinCount=%d",
					w1.pipeline.render.inlineSlots[pinnedSlot].pinCount)
			}
			if leaseSettled.Load() != 1 || exec.pendingAsyncCloses() != 0 {
				t.Fatalf("r2 counted closeLease did not settle in Phase A: settled=%d asyncCloses=%d",
					leaseSettled.Load(), exec.pendingAsyncCloses())
			}

			// Phase B effect dispatch is where Occluded() runs.
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				h.drainPendingEffects()
			}()
			wins[0].onOccluded = nil
			if recovered != "occluded-probe-in-phase-b" || occCalls.Load() == 0 {
				t.Fatalf("Phase B did not probe Occluded(): recovered=%v calls=%d", recovered, occCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("reset_device_retiring_stale_pending_submission_notifies_ui", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		var orderMu sync.Mutex
		var order []string
		record := func(ev string) {
			orderMu.Lock()
			order = append(order, ev)
			orderMu.Unlock()
		}

		renderEntered := make(chan struct{})
		renderRelease := make(chan struct{})
		resetCloseEntered := make(chan struct{})
		resetCloseRelease := make(chan struct{})
		gpuBE := &threadedFakeGPUBackend{
			onClose: func() {
				record("GPU.Close")
			},
			onNewSurface: func(seq int, s *threadedFakeSurface) error {
				if seq == 1 {
					s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						select {
						case <-renderEntered:
						default:
							close(renderEntered)
						}
						<-renderRelease
						return nil
					}
					s.onClose = func() {
						select {
						case <-resetCloseEntered:
						default:
							close(resetCloseEntered)
						}
						<-resetCloseRelease
						record("Surface1.Close")
					}
				}
				if seq == 2 {
					s.onClose = func() {
						record("Surface2.Close")
					}
				}
				return nil
			},
		}

		app := NewApp()
		app.SetQuitOnLastWindowClosed(false)
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			h := a.host.Load()
			exec := requireThreadedExec(t, h)
			sig := plat.lastSignal()

			// Step 1: verify fail-fast when any stale slot is still slotStateLive.
			exec.handleResetDeviceCmd(renderCommand{kind: cmdResetDevice, deviceEpoch: h.deviceEpoch + 1})
			gpuBE.mu.Lock()
			liveResetGPUCloses := gpuBE.closeCnt
			liveResetSurfCloses := gpuBE.surfaces[0].closeCnt + gpuBE.surfaces[1].closeCnt
			gpuBE.mu.Unlock()
			if liveResetGPUCloses != 0 || liveResetSurfCloses != 0 {
				t.Fatalf("handleResetDeviceCmd did not fail-fast on slotStateLive: gpuCloses=%d surfCloses=%d",
					liveResetGPUCloses, liveResetSurfCloses)
			}

			var pendingCompleteCalls atomic.Int32
			wins[0].completePresentFn = func(_ platform.PresentationFrame, presented bool) {
				if !presented {
					pendingCompleteCalls.Add(1)
					record("CompletePresent(false)")
				}
			}
			wins[1].onSetOffThread = func(active bool) {
				if !active {
					record("SetOffThreadSurface(false)")
				}
			}
			wins[1].onHoldRelease = func() {
				record("HoldRelease")
			}

			// Step 2: Frame 1 blocks render thread; close both w1 and w2 so both become legal
			// slotStateClosing stale slots under old deviceEpoch (len(a.windows) == 0), then
			// enqueue cmdResetDevice ahead of cmdCloseWindow and attach an unretired pending
			// submission on closing w1 so handleResetDeviceCmd settles both pending + closeLease.
			wins[0].h.Frame(platform.FrameInfo{})
			<-renderEntered
			w1.Close()
			w2.Close()

			h.deviceEpoch++
			exec.resetDevice(h, h.deviceEpoch)
			staleGen := w1.host.submittedGen + 1
			exec.mu.Lock()
			if s1 := exec.slots[w1.host]; s1 != nil {
				s1.pending = renderSubmission{
					submitGen:    staleGen,
					surfaceGen:   w1.host.surfaceGen,
					deviceEpoch:  s1.deviceEpoch,
					sceneSlot:    -1,
					presentCtrl:  wins[0],
					presentFrame: sharedThreadedPresFrame,
				}
				s1.hasPending = true
			}
			resetIdx := -1
			for i, c := range exec.cmds {
				if c.kind == cmdResetDevice {
					resetIdx = i
					break
				}
			}
			if resetIdx > 0 {
				resetCmd := exec.cmds[resetIdx]
				copy(exec.cmds[1:resetIdx+1], exec.cmds[:resetIdx])
				exec.cmds[0] = resetCmd
			}
			exec.mu.Unlock()
			if resetIdx < 0 {
				t.Fatal("resetDevice did not enqueue cmdResetDevice")
			}

			// Release Frame 1 and wait until handleResetDeviceCmd is blocked inside Surface1.Close().
			close(renderRelease)
			select {
			case <-resetCloseEntered:
			case <-time.After(time.Second):
				t.Fatal("handleResetDeviceCmd did not enter stale Surface1.Close()")
			}

			// Drain Frame 1's prior receipts cleanly; neither closing pending retirement nor w2's
			// hold lease may be exposed or settled before Surface.Close() + GPU.Close() finish.
			plat.drainPosts()
			if pendingCompleteCalls.Load() != 0 || wins[1].holdReleaseCalls.Load() != 0 || w1.host.lastAckedGen >= staleGen {
				t.Fatalf("reset leaked retired callbacks before Surface.Close completed: complete=%d hold=%d acked=%d staleGen=%d",
					pendingCompleteCalls.Load(), wins[1].holdReleaseCalls.Load(), w1.host.lastAckedGen, staleGen)
			}

			// Capture fresh wakeSig baseline strictly after Frame 1 settled and release Surface1.Close().
			sigBefore := sig.signalCalls.Load()
			exec.wakeSig.Reset()
			close(resetCloseRelease)

			if !exec.wakeSig.WaitOnUIThread(time.Second) || sig.signalCalls.Load() <= sigBefore {
				t.Fatalf("handleResetDeviceCmd did not emit a fresh UI wake after teardown: before=%d after=%d",
					sigBefore, sig.signalCalls.Load())
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.lastAckedGen >= staleGen && wins[0].holdReleaseCalls.Load() == 1 &&
					wins[1].holdReleaseCalls.Load() == 1 && exec.pendingAsyncCloses() == 0
			})

			orderMu.Lock()
			gotOrder := slices.Clone(order)
			orderMu.Unlock()
			idxSurf1 := slices.Index(gotOrder, "Surface1.Close")
			idxSurf2 := slices.Index(gotOrder, "Surface2.Close")
			idxGPU := slices.Index(gotOrder, "GPU.Close")
			idxCP := slices.Index(gotOrder, "CompletePresent(false)")
			idxOff := slices.Index(gotOrder, "SetOffThreadSurface(false)")
			idxHold := slices.Index(gotOrder, "HoldRelease")
			if idxSurf1 < 0 || idxSurf2 < 0 || idxGPU < 0 || idxCP < 0 || idxOff < 0 || idxHold < 0 {
				t.Fatalf("missing reset lifecycle events: order=%v", gotOrder)
			}
			if !(idxSurf1 < idxGPU && idxSurf2 < idxGPU && idxGPU < idxCP && idxGPU < idxOff && idxOff < idxHold) {
				t.Fatalf("invalid reset teardown ordering: got=%v", gotOrder)
			}
			wins[1].mu.Lock()
			w2OffHist := slices.Clone(wins[1].offThreadHistory)
			wins[1].mu.Unlock()
			if !slices.Equal(w2OffHist, []bool{true, false}) {
				t.Fatalf("async deferred close w2 offThreadHistory = %v, want [true false]", w2OffHist)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("reset_device_mid_destroy_timeout_abandons_remaining_stale_surfaces", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := newThreadedTestWindow(plat, opts, h)
			wins = append(wins, fw)
			return fw, nil
		}
		gpuBE := &threadedFakeGPUBackend{}

		app := NewApp()
		app.SetQuitOnLastWindowClosed(false)
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w2, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			plat.drainUntil(t, time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			h := a.host.Load()
			exec := requireThreadedExec(t, h)

			// Seed two legal closing stale surfaces and simulate waitTimedOut flipping during the
			// first surface's Close(); the remaining stale surface must switch to Abandon().
			s1 := newThreadedFakeSurface(nil)
			s2 := newThreadedFakeSurface(nil)
			var firstClosed atomic.Bool
			abandonedCh := make(chan struct{})
			flipTimeout := func() {
				if firstClosed.CompareAndSwap(false, true) {
					exec.mu.Lock()
					exec.waitTimedOut = true
					exec.mu.Unlock()
				}
			}
			onAbandonDone := func() {
				select {
				case <-abandonedCh:
				default:
					close(abandonedCh)
				}
			}
			s1.onClose = flipTimeout
			s2.onClose = flipTimeout
			s1.onAbandon = onAbandonDone
			s2.onAbandon = onAbandonDone

			oldEpoch := h.deviceEpoch
			exec.mu.Lock()
			if sl1 := exec.slots[w1.host]; sl1 != nil {
				sl1.state = slotStateClosing
				sl1.surf = s1
				sl1.deviceEpoch = oldEpoch
			}
			if sl2 := exec.slots[w2.host]; sl2 != nil {
				sl2.state = slotStateClosing
				sl2.surf = s2
				sl2.deviceEpoch = oldEpoch
			}
			exec.cmds = append(exec.cmds, renderCommand{kind: cmdResetDevice, deviceEpoch: oldEpoch + 1})
			exec.cond.Signal()
			exec.mu.Unlock()

			select {
			case <-abandonedCh:
			case <-time.After(time.Second):
				t.Fatal("timed out waiting for mid-destroy timeout Abandon() on remaining stale surface")
			}
			select {
			case <-exec.done:
			case <-time.After(time.Second):
				t.Fatal("render thread did not exit after waitTimedOut during reset")
			}

			s1.mu.Lock()
			c1, a1 := s1.closeCnt, s1.abandonCnt
			s1.mu.Unlock()
			s2.mu.Lock()
			c2, a2 := s2.closeCnt, s2.abandonCnt
			s2.mu.Unlock()
			if c1+c2 != 1 || a1+a2 != 1 {
				t.Fatalf("mid-destroy timeout did not switch remaining stale surface to Abandon: close=%d abandon=%d",
					c1+c2, a1+a2)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// Blocked WSI UI responsiveness test (ADR-040 §8) using webgputest.Device{Strict:true}
// ---------------------------------------------------------------------------

type blockingWebGPUDevice struct {
	*webgputest.Device
	mu             sync.Mutex
	blockCurrent   time.Duration
	blockSubmit    time.Duration
	blockPresent   time.Duration
	blockOnceHit   atomic.Bool
	enteredBlockCh chan struct{}
	releaseBlockCh chan struct{}
}

func (d *blockingWebGPUDevice) maybeBlock(dur time.Duration) {
	if dur <= 0 {
		return
	}
	if d.blockOnceHit.CompareAndSwap(false, true) {
		if d.enteredBlockCh != nil {
			close(d.enteredBlockCh)
		}
		if d.releaseBlockCh != nil {
			<-d.releaseBlockCh
		}
		time.Sleep(dur)
	}
}

func (d *blockingWebGPUDevice) CurrentTexture(s webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	d.mu.Lock()
	dur := d.blockCurrent
	d.mu.Unlock()
	d.maybeBlock(dur)
	return d.Device.CurrentTexture(s)
}

func (d *blockingWebGPUDevice) Submit(cmd webgpu.CommandBuffer) {
	d.mu.Lock()
	dur := d.blockSubmit
	d.mu.Unlock()
	d.maybeBlock(dur)
	d.Device.Submit(cmd)
}

func (d *blockingWebGPUDevice) Present(s webgpu.Surface) webgpu.SurfaceStatus {
	d.mu.Lock()
	dur := d.blockPresent
	d.mu.Unlock()
	d.maybeBlock(dur)
	return d.Device.Present(s)
}

func TestBlockedWSIThreadedProgress(t *testing.T) {
	blockDur := 60 * time.Millisecond
	if os.Getenv("AMBI_TEST_BLOCKED_WSI") == "1" {
		blockDur = 460 * time.Millisecond
	}

	stages := []struct {
		name         string
		applyBlockOn func(*blockingWebGPUDevice, time.Duration)
	}{
		{name: "current_texture", applyBlockOn: func(d *blockingWebGPUDevice, dur time.Duration) { d.blockCurrent = dur }},
		{name: "submit", applyBlockOn: func(d *blockingWebGPUDevice, dur time.Duration) { d.blockSubmit = dur }},
		{name: "present", applyBlockOn: func(d *blockingWebGPUDevice, dur time.Duration) { d.blockPresent = dur }},
	}

	for _, tc := range stages {
		t.Run(tc.name, func(t *testing.T) {
			plat := newThreadedFakePlatform()
			var wins []*threadedFakeWindow
			plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw := newThreadedTestWindow(plat, opts, h)
				wins = append(wins, fw)
				return fw, nil
			}
			baseDev := &webgputest.Device{Strict: true, DiscardCalls: true}
			dev := &blockingWebGPUDevice{
				Device:         baseDev,
				enteredBlockCh: make(chan struct{}),
				releaseBlockCh: make(chan struct{}),
			}
			tc.applyBlockOn(dev, blockDur)

			app := NewApp()
			err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) {
				return newGPUContextBackend(dev)
			}, renderExecThreaded, func(a *App) error {
				w1, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 100}, Div().Style(NewStyle().Width(160).Height(100).Build()))
				if werr != nil {
					return werr
				}
				w2, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 100}, Div().Style(NewStyle().Width(160).Height(100).Build()))
				if werr != nil {
					return werr
				}
				plat.drainUntil(t, 2*time.Second, func() bool {
					return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
				})

				// Trigger blocking WSI call on w1.
				wins[0].h.Frame(platform.FrameInfo{})
				select {
				case <-dev.enteredBlockCh:
				case <-time.After(2 * time.Second):
					t.Fatal("render thread did not enter blocking WSI call")
				}

				// While WSI is blocked on the render thread, UI Post and Agent Observe must
				// complete well within 250ms.
				start := time.Now()
				var postExecuted atomic.Bool
				if !a.Post(func() { postExecuted.Store(true) }) {
					t.Fatal("App.Post rejected while render thread blocked")
				}
				plat.drainPosts()
				if !postExecuted.Load() {
					t.Fatal("App.Post did not execute on UI thread while render thread blocked")
				}
				snap, aerr := w1.observeForAgent(false, 255)
				if aerr != nil || snap.Window == "" {
					t.Fatalf("Agent Observe failed while WSI blocked: snap=%+v err=%+v", snap, aerr)
				}
				if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
					t.Fatalf("UI responsiveness exceeded 250ms while WSI blocked: %v", elapsed)
				}

				// Release WSI block and confirm second window presents cleanly.
				close(dev.releaseBlockCh)
				wins[1].h.Frame(platform.FrameInfo{})
				plat.drainUntil(t, 3*time.Second, func() bool {
					return w1.host.presentedFrames >= 1 && w2.host.presentedFrames >= 1
				})
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatformWithMode: %v", err)
			}
			if len(baseDev.Violations) != 0 {
				t.Fatalf("webgputest strict violations: %v", baseDev.Violations)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Zero-allocation threaded frame handoff microbenchmark
// ---------------------------------------------------------------------------

func BenchmarkThreadedFrameHandoff(b *testing.B) {
	plat := newThreadedFakePlatform()
	var fw *threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = newThreadedTestWindow(plat, opts, h)
		return fw, nil
	}
	gpuBE := &threadedFakeGPUBackend{}
	app := NewApp()
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
		if werr != nil {
			return werr
		}
		deadline := time.Now().Add(2 * time.Second)
		for w.host.surfaceState != realSurfaceReady && time.Now().Before(deadline) {
			plat.drainPosts()
			time.Sleep(time.Millisecond)
		}
		if w.host.surfaceState != realSurfaceReady {
			b.Fatal("threaded surface did not become ready")
		}

		h := a.host.Load()
		exec := requireThreadedExec(b, h)
		sc := w.pipeline.render.workBuffer()
		sc.Reset(200, 120, scene.Color{})
		w.pipeline.render.swap()
		presented := w.pipeline.render.presentedScene()

		// Warm up surface configuration, receipt slices, and scene buffers.
		info := platform.FrameInfo{}
		w.host.presentDirty = presentDirtySurfaceConfig | presentDirtyFrame
		exec.submitFrame(h, w.host, presented, info)
		for w.host.presentedFrames == 0 {
			exec.drainReceipts(h, false)
		}

		// Measure steady UI-side submit + receipt settlement with pre-warmed pool.
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			target := w.host.presentGen + 1
			w.host.presentDirty = presentDirtyFrame
			exec.submitFrame(h, w.host, presented, info)
			for w.host.lastAckedGen < target {
				exec.drainReceipts(h, false)
			}
			plat.mu.Lock()
			clear(plat.posts)
			plat.posts = plat.posts[:0]
			plat.mu.Unlock()
		}
		b.StopTimer()
		return nil
	})
	if err != nil {
		b.Fatalf("runWithPlatformWithMode: %v", err)
	}
}
