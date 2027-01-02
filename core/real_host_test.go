package core

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type realTestAgentHook struct {
	onAdded   func(any)
	onRemoved func(any)
}

func (h *realTestAgentHook) OnWindowAdded(w any) {
	if h.onAdded != nil {
		h.onAdded(w)
	}
}
func (h *realTestAgentHook) OnWindowRemoved(w any) {
	if h.onRemoved != nil {
		h.onRemoved(w)
	}
}
func (h *realTestAgentHook) OnResolveWaiters(any) {}
func (h *realTestAgentHook) OnAppClosing()        {}

type fakePresFrame struct {
	id int
}

func (*fakePresFrame) BeforePresent() {}

type fakeRenderSurface struct {
	mu           sync.Mutex
	order        *[]string
	configureCnt int
	renderCnt    int
	closeCnt     int
	abandonCnt   int
	lastCfgW     int
	lastCfgH     int
	lastSubID    uint64
	lastPres     platform.PresentationFrame
	onConfigure  func(w, h int) error
	onRender     func(sc *scene.Scene, raster scene.GlyphRasterizer) error
	onClose      func()
	onAbandon    func()
}

func (s *fakeRenderSurface) record(ev string) {
	if s.order != nil {
		*s.order = append(*s.order, ev)
	}
}

func (s *fakeRenderSurface) Configure(w, h int) error {
	s.mu.Lock()
	s.configureCnt++
	s.lastCfgW, s.lastCfgH = w, h
	s.record("Configure")
	fn := s.onConfigure
	s.mu.Unlock()
	if fn != nil {
		return fn(w, h)
	}
	return nil
}

func (s *fakeRenderSurface) SetNextPresentation(frame platform.PresentationFrame) {
	s.mu.Lock()
	s.lastPres = frame
	s.record("SetNextPresentation")
	s.mu.Unlock()
}

func (s *fakeRenderSurface) SetNextFrame(frame uint64) {
	s.mu.Lock()
	s.lastSubID = frame
	s.record("SetNextFrame")
	s.mu.Unlock()
}

func (s *fakeRenderSurface) Render(sc *scene.Scene, raster scene.GlyphRasterizer) error {
	s.mu.Lock()
	s.renderCnt++
	s.record("Render")
	fn := s.onRender
	s.mu.Unlock()
	if fn != nil {
		return fn(sc, raster)
	}
	return nil
}

func (s *fakeRenderSurface) Abandon() {
	s.mu.Lock()
	s.abandonCnt++
	s.record("Surface.Abandon")
	fn := s.onAbandon
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (s *fakeRenderSurface) Close() {
	s.mu.Lock()
	s.closeCnt++
	s.record("Surface.Close")
	fn := s.onClose
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

type fakeGPUBackend struct {
	mu            sync.Mutex
	order         *[]string
	newSurfErr    error
	surfaces      []*fakeRenderSurface
	configureSurf func(*fakeRenderSurface)
	onClose       func()
	closeCnt      int
}

func (b *fakeGPUBackend) newSurface(platform.SurfaceTarget) (renderSurface, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.newSurfErr != nil {
		return nil, b.newSurfErr
	}
	s := &fakeRenderSurface{order: b.order}
	if b.configureSurf != nil {
		b.configureSurf(s)
	}
	b.surfaces = append(b.surfaces, s)
	return s, nil
}

func (b *fakeGPUBackend) close() {
	b.mu.Lock()
	b.closeCnt++
	if b.order != nil {
		*b.order = append(*b.order, "GPU.Close")
	}
	fn := b.onClose
	b.mu.Unlock()
	if fn != nil {
		fn()
	}
}

type fakeRealWindow struct {
	plat *fakeRealPlatform
	opts platform.WindowOptions
	h    platform.Handler

	width, height, scale float32
	bufW, bufH           int
	bufSizeCalls         int
	target               platform.SurfaceTarget

	occluded          bool
	preparePresentFn  func() platform.PresentationFrame
	completePresentFn func(platform.PresentationFrame, bool)
	holdDestroyNil    bool
	holdReleasedCnt   int
	order             *[]string

	requestFrameCnt int
	activateCnt     int
	hideCnt         int
	closeCnt        int
	closed          bool
	lastCursor      platform.Cursor
	cursors         []platform.Cursor
	title           string
}

func (w *fakeRealWindow) record(ev string) {
	if w.order != nil {
		*w.order = append(*w.order, ev)
	}
}

func (w *fakeRealWindow) Target() platform.SurfaceTarget { return w.target }
func (w *fakeRealWindow) Size() (float32, float32, float32) {
	return w.width, w.height, w.scale
}
func (w *fakeRealWindow) SetTitle(title string) { w.title = title }
func (w *fakeRealWindow) RequestFrame()         { w.requestFrameCnt++ }
func (w *fakeRealWindow) SetCursor(c platform.Cursor) {
	w.lastCursor = c
	w.cursors = append(w.cursors, c)
}
func (w *fakeRealWindow) SetTextInput(*platform.TextInput)       {}
func (w *fakeRealWindow) CommitsCompositionOnBlur() bool         { return true }
func (w *fakeRealWindow) SetKeyCapture(bool)                     {}
func (w *fakeRealWindow) PublishesAccessibility() bool           { return false }
func (w *fakeRealWindow) SetAccessibility(*platform.AXNode)      {}
func (w *fakeRealWindow) SyncHosts([]platform.HostSpec)          {}
func (w *fakeRealWindow) HostCommand(string, any) error          { return nil }
func (w *fakeRealWindow) HostSnapshot(string) platform.HostImage { return platform.HostImage{} }
func (w *fakeRealWindow) Activate()                              { w.activateCnt++ }
func (w *fakeRealWindow) Hide()                                  { w.hideCnt++ }
func (w *fakeRealWindow) Minimize()                              {}
func (w *fakeRealWindow) ToggleMaximize()                        {}
func (w *fakeRealWindow) Close() {
	if w.closed {
		return
	}
	w.closed = true
	w.closeCnt++
	w.record("PlatWindow.Close")
	if w.h != nil {
		w.h.Closed()
	}
}

type fakeRealWindowExtended struct {
	*fakeRealWindow
}

func (w fakeRealWindowExtended) Occluded() bool { return w.occluded }
func (w fakeRealWindowExtended) BufferSize() (int, int) {
	w.bufSizeCalls++
	return w.bufW, w.bufH
}
func (w fakeRealWindowExtended) PreparePresent() platform.PresentationFrame {
	w.record("PreparePresent")
	if w.preparePresentFn != nil {
		return w.preparePresentFn()
	}
	return &fakePresFrame{id: 1}
}
func (w fakeRealWindowExtended) CompletePresent(frame platform.PresentationFrame, presented bool) {
	if presented {
		w.record("CompletePresent(true)")
	} else {
		w.record("CompletePresent(false)")
	}
	if w.completePresentFn != nil {
		w.completePresentFn(frame, presented)
	}
}
func (w fakeRealWindowExtended) HoldDestroy() func() {
	if w.holdDestroyNil {
		return nil
	}
	return func() {
		w.holdReleasedCnt++
		w.record("DeferredDestroy.Release")
	}
}

type fakeRealPlatform struct {
	mu           sync.Mutex
	appHandler   platform.AppHandler
	shutdownHook func()
	identity     platform.AppIdentity
	setIDCalls   int

	posts       []func()
	postCalls   int
	quitCh      chan struct{}
	quitOnce    sync.Once
	quitCalls   atomic.Int32
	fatalTitle  string
	fatalMsg    string
	fatalCnt    int
	onShowFatal func(title, message string)

	windows          []*fakeRealWindow
	onNewWindow      func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error)
	runLoopDriver    func(p *fakeRealPlatform, ready func()) error
	skipShutdownHook bool
}

func newFakeRealPlatform() *fakeRealPlatform {
	return &fakeRealPlatform{
		quitCh: make(chan struct{}),
	}
}

func (p *fakeRealPlatform) SetIdentity(id platform.AppIdentity) {
	p.mu.Lock()
	p.identity = id
	p.setIDCalls++
	p.mu.Unlock()
}

func (p *fakeRealPlatform) SetShutdownHook(fn func()) {
	p.mu.Lock()
	p.shutdownHook = fn
	p.mu.Unlock()
}

func (p *fakeRealPlatform) FlushPendingDestroys() {}

func (p *fakeRealPlatform) ShowFatalMessage(title, message string) {
	p.mu.Lock()
	p.fatalTitle = title
	p.fatalMsg = message
	p.fatalCnt++
	fn := p.onShowFatal
	p.mu.Unlock()
	if fn != nil {
		fn(title, message)
	}
}

func (p *fakeRealPlatform) Run(ready func()) error {
	if p.runLoopDriver != nil {
		err := p.runLoopDriver(p, ready)
		if !p.skipShutdownHook {
			p.invokeShutdownHook()
		}
		return err
	}
	if ready != nil {
		ready()
	}
	p.drainPosts()
	if !p.skipShutdownHook {
		p.invokeShutdownHook()
	}
	return nil
}

func (p *fakeRealPlatform) invokeShutdownHook() {
	p.mu.Lock()
	hook := p.shutdownHook
	p.shutdownHook = nil
	p.mu.Unlock()
	if hook != nil {
		hook()
	}
}

func (p *fakeRealPlatform) drainPosts() {
	for {
		p.mu.Lock()
		if len(p.posts) == 0 {
			p.mu.Unlock()
			return
		}
		batch := p.posts
		p.posts = nil
		p.mu.Unlock()
		for _, fn := range batch {
			if fn != nil {
				fn()
			}
		}
	}
}

func (p *fakeRealPlatform) Quit() {
	p.quitCalls.Add(1)
	p.quitOnce.Do(func() {
		close(p.quitCh)
	})
}

func (p *fakeRealPlatform) Post(fn func()) {
	if fn == nil {
		return
	}
	p.mu.Lock()
	p.postCalls++
	p.posts = append(p.posts, fn)
	p.mu.Unlock()
}

func (p *fakeRealPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	if p.onNewWindow != nil {
		return p.onNewWindow(opts, h)
	}
	fw := &fakeRealWindow{
		plat:   p,
		opts:   opts,
		h:      h,
		width:  opts.Width,
		height: opts.Height,
		scale:  1,
		title:  opts.Title,
	}
	p.mu.Lock()
	p.windows = append(p.windows, fw)
	p.mu.Unlock()
	return fw, nil
}

func (p *fakeRealPlatform) DoubleClickInterval() time.Duration {
	return platform.DefaultDoubleClickInterval
}
func (p *fakeRealPlatform) ReadClipboard() (string, bool)                                          { return "", false }
func (p *fakeRealPlatform) WriteClipboard(string)                                                  {}
func (p *fakeRealPlatform) OpenFiles(context.Context, platform.OpenOptions, func([]string, error)) {}
func (p *fakeRealPlatform) SaveFile(context.Context, platform.SaveOptions, func(string, error))    {}
func (p *fakeRealPlatform) SetMenus([]platform.Menu, func(string))                                 {}
func (p *fakeRealPlatform) MotionMode(bool) platform.MotionMode                                    { return platform.MotionFull }
func (p *fakeRealPlatform) DarkAppearance() bool                                                   { return false }
func (p *fakeRealPlatform) WatchAppearance(func())                                                 {}
func (p *fakeRealPlatform) SetAppHandler(h platform.AppHandler) {
	p.mu.Lock()
	p.appHandler = h
	p.mu.Unlock()
}

func (p *fakeRealPlatform) getAppHandler() platform.AppHandler {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.appHandler
}

var (
	_ platform.Platform            = (*fakeRealPlatform)(nil)
	_ platform.IdentityPlatform    = (*fakeRealPlatform)(nil)
	_ platform.ShutdownCoordinator = (*fakeRealPlatform)(nil)
	_ platform.FatalMessageBox     = (*fakeRealPlatform)(nil)
)

// Anchor #1: Dual-track visibility (w.hidden vs platVisible) + presentedFrames + OnActiveChange.
func TestRealWindowDualTrackVisibilityStepMatrix(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}
	var fw *fakeRealWindow
	var presResult bool
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{
			plat:   plat,
			opts:   opts,
			h:      h,
			width:  opts.Width,
			height: opts.Height,
			scale:  2,
			bufW:   int(opts.Width * 2),
			bufH:   int(opts.Height * 2),
		}
		fw.completePresentFn = func(_ platform.PresentationFrame, presented bool) {
			presResult = presented
		}
		return fakeRealWindowExtended{fw}, nil
	}

	var activeEvents []bool
	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		w, err := a.OpenWindow(WindowOptions{
			Title:  "DualTrack",
			Width:  200,
			Height: 100,
			OnActiveChange: func(cx *Cx, active bool) {
				if cx == nil || cx.win != nil && cx.win.ID() == 0 {
					t.Fatal("OnActiveChange received invalid Cx")
				}
				activeEvents = append(activeEvents, active)
			},
		}, Div())
		if err != nil {
			t.Fatalf("OpenWindow: %v", err)
		}
		if w.ID() == 0 || !w.Visible() || w.Active() || w.Closed() {
			t.Fatalf("initial window state id=%d vis=%v active=%v closed=%v", w.ID(), w.Visible(), w.Active(), w.Closed())
		}
		if !w.host.platVisible || w.hidden {
			t.Fatalf("step 1 seed mismatch: hidden=%v platVisible=%v", w.hidden, w.host.platVisible)
		}

		// Step 1: visible -> Frame -> presentedFrames == 1.
		fw.h.Frame(platform.FrameInfo{})
		if w.host.presentedFrames != 1 || !presResult {
			t.Fatalf("step 1 presentedFrames=%d presResult=%v, want 1/true", w.host.presentedFrames, presResult)
		}

		// Activate via FocusChanged -> OnActiveChange(true), duplicate suppressed.
		fw.h.FocusChanged(true)
		fw.h.FocusChanged(true)
		if !w.Active() || !slices.Equal(activeEvents, []bool{true}) {
			t.Fatalf("after FocusChanged(true): active=%v events=%v", w.Active(), activeEvents)
		}

		// Step 2: Hide() before VisibilityChanged(false) -> logical hidden=true, platVisible=true.
		w.Hide()
		if w.Visible() || !w.hidden || !w.host.platVisible || fw.hideCnt != 1 {
			t.Fatalf("step 2 mismatch: visible=%v hidden=%v platVisible=%v hideCnt=%d",
				w.Visible(), w.hidden, w.host.platVisible, fw.hideCnt)
		}

		// Step 3: VisibilityChanged(false) -> hidden=true, platVisible=false; Frame must not present.
		fw.h.VisibilityChanged(false)
		if !w.hidden || w.host.platVisible {
			t.Fatalf("step 3 mismatch: hidden=%v platVisible=%v", w.hidden, w.host.platVisible)
		}
		fw.h.Frame(platform.FrameInfo{ContentLost: true})
		if w.host.presentedFrames != 1 {
			t.Fatalf("step 3 Frame presented while platVisible=false: presentedFrames=%d", w.host.presentedFrames)
		}

		// Step 4: Activate() before VisibilityChanged(true) -> logical hidden=false, platVisible=false.
		w.Activate()
		if !w.Visible() || w.hidden || w.host.platVisible || fw.activateCnt != 1 {
			t.Fatalf("step 4 mismatch: visible=%v hidden=%v platVisible=%v activateCnt=%d",
				w.Visible(), w.hidden, w.host.platVisible, fw.activateCnt)
		}
		fw.h.Frame(platform.FrameInfo{})
		if w.host.presentedFrames != 1 {
			t.Fatalf("step 4 Frame presented before VisibilityChanged(true): presentedFrames=%d", w.host.presentedFrames)
		}

		// Step 5: VisibilityChanged(true) -> platVisible=true, requests frame, Frame presents -> presentedFrames == 2.
		reqBefore := fw.requestFrameCnt
		fw.h.VisibilityChanged(true)
		if w.hidden || !w.host.platVisible || fw.requestFrameCnt != reqBefore+1 {
			t.Fatalf("step 5 mismatch: hidden=%v platVisible=%v req=%d->%d",
				w.hidden, w.host.platVisible, reqBefore, fw.requestFrameCnt)
		}
		fw.h.Frame(platform.FrameInfo{})
		if w.host.presentedFrames != 2 || !presResult {
			t.Fatalf("step 5 presentedFrames=%d presResult=%v, want 2/true", w.host.presentedFrames, presResult)
		}

		// Render error must NOT increment presentedFrames and must pass presented=false.
		gpuBE.surfaces[0].onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
			return errors.New("transient")
		}
		fw.h.Frame(platform.FrameInfo{ContentLost: true})
		if w.host.presentedFrames != 2 || presResult {
			t.Fatalf("failed render incremented presentedFrames=%d presResult=%v", w.host.presentedFrames, presResult)
		}
		gpuBE.surfaces[0].onRender = nil

		// Close while active must emit paired OnActiveChange(false) per ADR-066.
		w.Close()
		if !slices.Equal(activeEvents, []bool{true, false}) {
			t.Fatalf("paired OnActiveChange on close = %v, want [true false]", activeEvents)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

// Anchor #2: Opening reentry guard + Surface-first rollback + OpenWindow validation order + Run setup error.
func TestRealWindowOpeningReentryAndSurfaceFirstRollback(t *testing.T) {
	t.Run("ValidationOrderZeroOnError", func(t *testing.T) {
		var reported []error
		a := NewApp()
		a.OnError(func(err error) { reported = append(reported, err) })

		// 1) host == nil on live app.
		if _, err := a.OpenWindow(WindowOptions{}, Div()); !errors.Is(err, errRealHostNotRunning) {
			t.Fatalf("OpenWindow without host err = %v, want errRealHostNotRunning", err)
		}
		// 2) opts.Parent checked BEFORE host == nil (D4663 #G1).
		otherApp := NewApp()
		defer otherApp.closeApp()
		foreignWin := &Window{app: otherApp}
		if _, err := a.OpenWindow(WindowOptions{Parent: foreignWin}, Div()); !errors.Is(err, errInvalidWindowParent) {
			t.Fatalf("OpenWindow foreign parent err = %v, want errInvalidWindowParent", err)
		}
		// 3) Closed app checked FIRST even with invalid parent.
		a.closeApp()
		if _, err := a.OpenWindow(WindowOptions{Parent: foreignWin}, Div()); !errors.Is(err, errAppClosed) {
			t.Fatalf("OpenWindow closed app err = %v, want errAppClosed", err)
		}
		if len(reported) != 0 {
			t.Fatalf("OpenWindow failures must not report to OnError, got %v", reported)
		}

		// 4) P1-4: Real-host Parent validation & platOpts.Parent forwarding.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var capturedOpts []platform.WindowOptions
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			capturedOpts = append(capturedOpts, opts)
			return &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}, nil
		}
		liveApp := NewApp()
		err := liveApp.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(la *App) error {
			// Headless window belonging to same App must be rejected as Parent.
			headlessWin := &Window{app: la, headless: true}
			if _, werr := la.OpenWindow(WindowOptions{Parent: headlessWin}, Div()); !errors.Is(werr, errInvalidWindowParent) {
				t.Fatalf("headless parent err = %v, want errInvalidWindowParent", werr)
			}
			// Opening-state real window belonging to same App must be rejected as Parent.
			openingWin := &Window{app: la, plat: &fakeRealWindow{}}
			openingWin.host = &realWindowHost{win: openingWin, state: realWinOpening}
			if _, werr := la.OpenWindow(WindowOptions{Parent: openingWin}, Div()); !errors.Is(werr, errInvalidWindowParent) {
				t.Fatalf("opening parent err = %v, want errInvalidWindowParent", werr)
			}

			// Valid open real parent forwards platOpts.Parent == parentWin.plat.
			parentWin, werr := la.OpenWindow(WindowOptions{Title: "Parent", Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			childWin, werr := la.OpenWindow(WindowOptions{Title: "Child", Width: 120, Height: 80, Parent: parentWin}, Div())
			if werr != nil {
				return werr
			}
			if len(capturedOpts) != 2 || capturedOpts[1].Parent != parentWin.plat {
				t.Fatalf("child platOpts.Parent = %v, want %v", capturedOpts[len(capturedOpts)-1].Parent, parentWin.plat)
			}
			childWin.Close()

			// Closed real parent must be rejected.
			parentWin.Close()
			if _, werr := la.OpenWindow(WindowOptions{Parent: parentWin}, Div()); !errors.Is(werr, errInvalidWindowParent) {
				t.Fatalf("closed parent err = %v, want errInvalidWindowParent", werr)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform (Parent validation): %v", err)
		}
	})

	t.Run("OpeningReentryBlockedAndOnWindowAddedRollback", func(t *testing.T) {
		var order []string
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{order: &order}
		var openedWin *fakeRealWindow

		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{
				plat:   plat,
				opts:   opts,
				h:      h,
				width:  opts.Width,
				height: opts.Height,
				scale:  1,
				order:  &order,
			}
			// Simulate synchronous Win32 CreateWindowExW callbacks during Opening.
			h.Resized(999, 888, 2)
			h.FocusChanged(true)
			h.Frame(platform.FrameInfo{ContentLost: true})
			h.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 10, Y: 10})
			if h.Key(platform.KeyEvent{Down: true, Key: "a", Text: "a", TextInputCandidate: true}) {
				t.Fatal("Opening window must reject Key")
			}
			openedWin = fw
			return fw, nil
		}

		app := NewApp()
		var onClosedCnt int
		panicOnAdd := true
		hook := &realTestAgentHook{
			onAdded: func(any) {
				if panicOnAdd {
					panic("on-window-added-real-boom")
				}
			},
		}
		_, err := corebridge.AppBridge(app).AttachAgentHook(hook)
		if err != nil {
			t.Fatalf("AttachAgentHook: %v", err)
		}

		err = app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var gotPanic any
			func() {
				defer func() { gotPanic = recover() }()
				_, _ = a.OpenWindow(WindowOptions{
					Title:    "Rollback",
					Width:    300,
					Height:   200,
					OnClosed: func() { onClosedCnt++ },
				}, Div())
			}()
			if gotPanic != "on-window-added-real-boom" {
				t.Fatalf("panic = %#v, want on-window-added-real-boom", gotPanic)
			}
			if len(a.Windows()) != 0 {
				t.Fatalf("windows leaked after rollback: %d", len(a.Windows()))
			}
			if onClosedCnt != 0 {
				t.Fatalf("OnClosed ran during rollback: %d", onClosedCnt)
			}
			// Surface.Close must precede PlatWindow.Close (Surface-first).
			surfIdx := slices.Index(order, "Surface.Close")
			winIdx := slices.Index(order, "PlatWindow.Close")
			if surfIdx < 0 || winIdx < 0 || surfIdx > winIdx {
				t.Fatalf("rollback order = %v, want Surface.Close before PlatWindow.Close", order)
			}
			if openedWin == nil || gpuBE.closeCnt != 1 {
				t.Fatalf("expected GPU release on 0-window rollback, closeCnt=%d", gpuBE.closeCnt)
			}

			// Reentrant w.Close() inside OnWindowAdded returns errWindowClosedDuringOpen cleanly.
			panicOnAdd = false
			hook.onAdded = func(w any) {
				if aw, ok := w.(agentWindowHandle); ok && aw.win != nil {
					aw.win.Close()
				}
			}
			if _, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 120}, Div()); !errors.Is(werr, errWindowClosedDuringOpen) {
				t.Fatalf("reentrant close in OnWindowAdded err = %v, want errWindowClosedDuringOpen", werr)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("SyncClosedDuringOpeningSingleAndMultiWindow", func(t *testing.T) {
		// 1) Single-window: platform synchronously fires Handler.Closed() inside NewWindow.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var onClosedCnt int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			h.Closed()
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			if _, werr := a.OpenWindow(WindowOptions{
				Width:    200,
				Height:   120,
				OnClosed: func() { onClosedCnt++ },
			}, Div()); !errors.Is(werr, errWindowClosedDuringOpen) {
				t.Fatalf("single-window sync Closed during Opening err = %v, want errWindowClosedDuringOpen", werr)
			}
			if len(gpuBE.surfaces) != 0 || onClosedCnt != 0 || len(a.Windows()) != 0 || gpuBE.closeCnt != 1 || plat.quitCalls.Load() != 0 {
				t.Fatalf("single-window sync Closed state mismatch: surfs=%d onClosed=%d wins=%d gpuClose=%d quit=%d",
					len(gpuBE.surfaces), onClosedCnt, len(a.Windows()), gpuBE.closeCnt, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform (single): %v", err)
		}

		// 2) Multi-window: w1 stays alive while w2 hits sync Closed() inside NewWindow,
		//    and w3 hits sync Closed() inside gpu.newSurface() (Surface-first rollback).
		var order []string
		plat2 := newFakeRealPlatform()
		gpuBE2 := &fakeGPUBackend{order: &order}
		var winSeq int
		var w3Fake *fakeRealWindow
		plat2.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			winSeq++
			fw := &fakeRealWindow{plat: plat2, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1, order: &order}
			if winSeq == 2 {
				h.Closed()
			}
			if winSeq == 3 {
				w3Fake = fw
			}
			return fw, nil
		}

		app2 := NewApp()
		var w2Closed, w3Closed int
		err = app2.runWithPlatform(plat2, func() (gpuBackend, error) { return gpuBE2, nil }, func(a *App) error {
			w1, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if err != nil {
				return err
			}
			if _, werr := a.OpenWindow(WindowOptions{
				Width:    180,
				Height:   100,
				OnClosed: func() { w2Closed++ },
			}, Div()); !errors.Is(werr, errWindowClosedDuringOpen) {
				t.Fatalf("multi-window sync Closed during NewWindow err = %v, want errWindowClosedDuringOpen", werr)
			}
			if len(gpuBE2.surfaces) != 1 || w2Closed != 0 || gpuBE2.closeCnt != 0 || len(a.Windows()) != 1 || w1.Closed() {
				t.Fatalf("multi-window sync Closed state mismatch: surfs=%d w2Closed=%d gpuClose=%d wins=%d w1Closed=%v",
					len(gpuBE2.surfaces), w2Closed, gpuBE2.closeCnt, len(a.Windows()), w1.Closed())
			}

			// w3: sync Closed() inside newSurface triggers Surface-first abortOpening(pw, true).
			order = nil
			gpuBE2.configureSurf = func(*fakeRenderSurface) {
				if w3Fake != nil {
					w3Fake.h.Closed()
				}
			}
			if _, werr := a.OpenWindow(WindowOptions{
				Width:    180,
				Height:   100,
				OnClosed: func() { w3Closed++ },
			}, Div()); !errors.Is(werr, errWindowClosedDuringOpen) {
				t.Fatalf("sync Closed during newSurface err = %v, want errWindowClosedDuringOpen", werr)
			}
			gpuBE2.configureSurf = nil
			surfIdx := slices.Index(order, "Surface.Close")
			winIdx := slices.Index(order, "PlatWindow.Close")
			if surfIdx < 0 || winIdx < 0 || surfIdx > winIdx || w3Closed != 0 || gpuBE2.closeCnt != 0 || len(a.Windows()) != 1 {
				t.Fatalf("newSurface abort order/state mismatch: order=%v w3Closed=%d gpuClose=%d wins=%d",
					order, w3Closed, gpuBE2.closeCnt, len(a.Windows()))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform (multi): %v", err)
		}
	})

	t.Run("RollbackSecondaryPanicIsolation", func(t *testing.T) {
		// 1) Secondary panic in OnWindowRemoved during rollback must NOT mask original OnWindowAdded panic,
		//    and must still honor Surface-first -> PlatWindow.Close -> GPU release.
		var order []string
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{order: &order}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			return &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1, order: &order}, nil
		}

		app := NewApp()
		hook := &realTestAgentHook{
			onAdded:   func(any) { panic("on-window-added-primary") },
			onRemoved: func(any) { panic("on-window-removed-secondary") },
		}
		if _, err := corebridge.AppBridge(app).AttachAgentHook(hook); err != nil {
			t.Fatalf("AttachAgentHook: %v", err)
		}
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var gotPanic any
			func() {
				defer func() { gotPanic = recover() }()
				_, _ = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			}()
			if gotPanic != "on-window-added-primary" {
				t.Fatalf("rollback masked primary panic: got %#v, want on-window-added-primary", gotPanic)
			}
			surfIdx := slices.Index(order, "Surface.Close")
			winIdx := slices.Index(order, "PlatWindow.Close")
			if surfIdx < 0 || winIdx < 0 || surfIdx > winIdx {
				t.Fatalf("rollback order = %v, want Surface.Close before PlatWindow.Close", order)
			}
			if len(a.Windows()) != 0 || gpuBE.closeCnt != 1 {
				t.Fatalf("secondary-panic rollback leaked state: wins=%d gpuClose=%d", len(a.Windows()), gpuBE.closeCnt)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform (secondary panic): %v", err)
		}

		// 2) G-A-P1-2: Secondary panics in Surface.Close AND pw.Close inside rollbackFailedOpen
		//    must NOT mask the primary OnWindowAdded panic, and must still run pw.Close +
		//    destroyCore so no orphan window remains in a.windows and drainableWinCount == 0.
		t.Run("RollbackFailedOpenSurfaceAndCloseSecondaryPanic", func(t *testing.T) {
			var order2 []string
			plat2 := newFakeRealPlatform()
			gpuBE2 := &fakeGPUBackend{order: &order2}
			var pwCloseInvoked int
			plat2.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw := &fakeRealWindow{plat: plat2, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1, order: &order2}
				return &r3ClosePanicWindow{
					fakeRealWindow: fw,
					onClosePanic: func() {
						pwCloseInvoked++
						panic("rollback-pw-close-secondary")
					},
				}, nil
			}
			gpuBE2.configureSurf = func(s *fakeRenderSurface) {
				s.onClose = func() { panic("rollback-surface-close-secondary") }
			}

			app2 := NewApp()
			if _, herr := corebridge.AppBridge(app2).AttachAgentHook(&realTestAgentHook{
				onAdded: func(any) { panic("on-window-added-primary-2") },
			}); herr != nil {
				t.Fatalf("AttachAgentHook: %v", herr)
			}
			err2 := app2.runWithPlatform(plat2, func() (gpuBackend, error) { return gpuBE2, nil }, func(a *App) error {
				var gotPanic any
				func() {
					defer func() { gotPanic = recover() }()
					_, _ = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
				}()
				if gotPanic != "on-window-added-primary-2" {
					t.Fatalf("rollback masked primary panic: got %#v, want on-window-added-primary-2", gotPanic)
				}
				a.postMu.Lock()
				drainable := a.drainableWinCount
				a.postMu.Unlock()
				if pwCloseInvoked != 1 || len(a.windows) != 0 || drainable != 0 || gpuBE2.closeCnt != 1 {
					t.Fatalf("rollback secondary-panic leaked state: pwClose=%d wins=%d drainable=%d gpuClose=%d",
						pwCloseInvoked, len(a.windows), drainable, gpuBE2.closeCnt)
				}
				return nil
			})
			if err2 != nil {
				t.Fatalf("runWithPlatform (rollback secondary): %v", err2)
			}
		})

		// 3) G-A-P1-2: Panic in releaseSurfaceWithDeferredDestroy inside abortOpening must still
		//    execute pw.Close and schedule zero-window GPU release without leaking native window.
		t.Run("AbortOpeningSurfacePanicStillClosesWindowAndReleasesGPU", func(t *testing.T) {
			var order3 []string
			plat3 := newFakeRealPlatform()
			gpuBE3 := &fakeGPUBackend{order: &order3}
			var fw3 *fakeRealWindow
			plat3.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw3 = &fakeRealWindow{plat: plat3, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1, order: &order3}
				return fw3, nil
			}
			gpuBE3.configureSurf = func(s *fakeRenderSurface) {
				s.onClose = func() { panic("abort-opening-surf-panic") }
				// Abort opening immediately after newSurface returns so openWindowBody
				// takes the defer abortOpening(pw, true) path with a live surface.
				if fw3 != nil {
					fw3.h.Closed()
				}
			}

			app3 := NewApp()
			err3 := app3.runWithPlatform(plat3, func() (gpuBackend, error) { return gpuBE3, nil }, func(a *App) error {
				var gotPanic any
				func() {
					defer func() { gotPanic = recover() }()
					_, _ = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
				}()
				if gotPanic != "abort-opening-surf-panic" {
					t.Fatalf("abortOpening panic = %#v, want abort-opening-surf-panic", gotPanic)
				}
				a.postMu.Lock()
				drainable := a.drainableWinCount
				a.postMu.Unlock()
				if fw3.closeCnt != 1 || len(a.windows) != 0 || drainable != 0 || gpuBE3.closeCnt != 1 {
					t.Fatalf("abortOpening leaked resources after surface panic: pwClose=%d wins=%d drainable=%d gpuClose=%d",
						fw3.closeCnt, len(a.windows), drainable, gpuBE3.closeCnt)
				}
				return nil
			})
			if err3 != nil {
				t.Fatalf("runWithPlatform (abortOpening): %v", err3)
			}
		})
	})

	t.Run("RunIdentityAndSetupErrorCleanup", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		wantErr := errors.New("setup-boom")

		app := NewApp()
		var postAfterSetupErr bool
		var termPendingAfterSetupErr bool
		plat.runLoopDriver = func(p *fakeRealPlatform, ready func()) error {
			ready()
			// P2-1: setup error immediately flips acceptingPosts=false and stopPhase=hostTerminateDeferred.
			postAfterSetupErr = app.Post(func() {})
			if h := app.host.Load(); h != nil {
				termPendingAfterSetupErr = h.stopPhaseValue() == hostTerminateDeferred
			}
			p.drainPosts()
			return nil
		}

		app.ensureSysOps().identity = AppIdentity{ID: "dev.ambi.test", Name: "AmbiTest", Version: "1.0"}
		var onClosedCnt int
		gotErr := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			if plat.identity.ID != "dev.ambi.test" || plat.setIDCalls != 1 {
				t.Fatalf("SetIdentity not applied before setup: id=%+v calls=%d", plat.identity, plat.setIDCalls)
			}
			_, err := a.OpenWindow(WindowOptions{
				Width:    200,
				Height:   120,
				OnClosed: func() { onClosedCnt++ },
			}, Div())
			if err != nil {
				t.Fatalf("OpenWindow: %v", err)
			}
			return wantErr
		})
		if !errors.Is(gotErr, wantErr) {
			t.Fatalf("runWithPlatform err = %v, want %v", gotErr, wantErr)
		}
		if postAfterSetupErr || !termPendingAfterSetupErr {
			t.Fatalf("setup error fail-closed flags mismatch: postAccepted=%v terminatePending=%v",
				postAfterSetupErr, termPendingAfterSetupErr)
		}
		if onClosedCnt != 1 || gpuBE.closeCnt != 1 || app.fonts.sys != nil || app.isAlive() {
			t.Fatalf("setup error cleanup incomplete: onClosed=%d gpuClose=%d fonts=%v alive=%v",
				onClosedCnt, gpuBE.closeCnt, app.fonts.sys, app.isAlive())
		}
	})
}

// Anchor #3 (D4671 / D4674): Terminate() normal safepoint (setup) vs Fail-Safe Defer to Safepoint
// across all engine, host callback, window opening/closing, GPU surface op, and tx busy phases.
func TestRealAppTerminateNormalAndDeferToSafepoint(t *testing.T) {
	t.Run("NormalSafepointTerminateAndIdempotentShutdownHook", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var reopenErr error
		var onClosedCnt int

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			_, err := a.OpenWindow(WindowOptions{
				Width:  200,
				Height: 150,
				OnClosed: func() {
					onClosedCnt++
					// Reentrant OpenWindow during shutdownSync must fail because lifeState == appClosing.
					_, reopenErr = a.OpenWindow(WindowOptions{Width: 100, Height: 100}, Div())
				},
			}, Div())
			if err != nil {
				t.Fatalf("OpenWindow: %v", err)
			}
			plat.getAppHandler().Terminate()
			// After safepoint Terminate: everything is torn down once and stopPhase == hostStopped.
			h := a.host.Load()
			if h.stopPhaseValue() != hostStopped {
				t.Fatalf("post-Terminate stopPhase=%v, want hostStopped", h.stopPhaseValue())
			}
			if plat.quitCalls.Load() < 1 || gpuBE.closeCnt != 1 || a.fonts.sys != nil || a.isAlive() {
				t.Fatalf("post-Terminate teardown mismatch: quit=%d gpuClose=%d fonts=%v alive=%v",
					plat.quitCalls.Load(), gpuBE.closeCnt, a.fonts.sys, a.isAlive())
			}
			if !errors.Is(reopenErr, errAppClosed) {
				t.Fatalf("reentrant OpenWindow during shutdownSync err = %v, want errAppClosed", reopenErr)
			}
			// Subsequent onPlatformShutdownHook must be an idempotent no-op.
			plat.invokeShutdownHook()
			if gpuBE.closeCnt != 1 || onClosedCnt != 1 {
				t.Fatalf("shutdownHook was not idempotent: gpuClose=%d onClosed=%d", gpuBE.closeCnt, onClosedCnt)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	// All D4671 / D4674 busy phases must defer cleanly with zero destruction,
	// then complete via the single canonical shutdownSync in onPlatformShutdownHook.
	busyPhases := []string{
		"inConfigure",
		"inRender",
		"producingFrame",
		"drainingUnmounts",
		"finalizingWinDepth",
		"phaseBuild",
		"verifyReadOnly",
		"windowRun",
		"pointerOnClick",
		"onCloseRequest",
		"onClosed",
		"realWinClosingOnActiveChange",
		"newWindow",
		"newSurface",
		"surfaceClose",
		"surfaceAbandon",
		"onWindowAdded",
		"inFrameOrWorkTx",
		"nestedTxFocusInOnActiveChange",
		"directNotifyOnActiveChangeNoTx",
		"nestedFocusInFrameAndFatalModal",
		"closedWinTxAndFatalModalWithSibling",
		"zeroWindowGPUClose",
	}
	for _, phase := range busyPhases {
		t.Run("BusyPhase_"+phase, func(t *testing.T) {
			plat := newFakeRealPlatform()
			gpuBE := &fakeGPUBackend{}
			var fw *fakeRealWindow
			plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw = &fakeRealWindow{
					plat:   plat,
					opts:   opts,
					h:      h,
					width:  opts.Width,
					height: opts.Height,
					scale:  1,
				}
				return fw, nil
			}

			app := NewApp()
			var triggered bool
			var deferredAssertErr error

			assertDeferredInPlace := func(a *App, surf *fakeRenderSurface) {
				h := a.host.Load()
				if gpuBE.closeCnt != 0 || (surf != nil && surf.closeCnt != 0) || h.raster == nil || a.fonts.sys == nil {
					deferredAssertErr = errors.New("busy-phase Terminate destroyed GPU/Surface/Raster/Fonts")
					return
				}
				if !a.isAlive() {
					deferredAssertErr = errors.New("busy-phase Terminate mutated lifeState/closedCh")
					return
				}
				if h.stopPhaseValue() != hostTerminateDeferred {
					deferredAssertErr = errors.New("busy-phase Terminate did not advance stopPhase to hostTerminateDeferred")
					return
				}
				if plat.quitCalls.Load() < 1 {
					deferredAssertErr = errors.New("busy-phase Terminate did not call Quit")
				}
			}

			err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
				switch phase {
				case "inConfigure":
					w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					surf := gpuBE.surfaces[0]
					surf.onConfigure = func(int, int) error {
						triggered = true
						plat.getAppHandler().Terminate()
						assertDeferredInPlace(a, surf)
						return nil
					}
					fw.h.Frame(platform.FrameInfo{})
					// P1-2: Configure succeeded, but Terminate deferred mid-Configure, so Render MUST NOT run.
					if surf.renderCnt != 0 || w.host.presentedFrames != 0 {
						t.Fatalf("inConfigure defer did not skip Render: renderCnt=%d presented=%d",
							surf.renderCnt, w.host.presentedFrames)
					}

				case "inRender":
					_, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					surf := gpuBE.surfaces[0]
					surf.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						triggered = true
						plat.getAppHandler().Terminate()
						assertDeferredInPlace(a, surf)
						return nil
					}
					fw.h.Frame(platform.FrameInfo{})

				case "producingFrame":
					_, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(*Cx) Element {
						if !triggered {
							triggered = true
							plat.getAppHandler().Terminate()
							assertDeferredInPlace(a, gpuBE.surfaces[0])
						}
						return Div()
					}))
					if err != nil {
						return err
					}
					reqBefore := fw.requestFrameCnt
					fw.h.Frame(platform.FrameInfo{})
					// Handler.Frame MUST skip Surface.Render() and RequestFrame() once terminatePending is set.
					if gpuBE.surfaces[0].renderCnt != 0 {
						t.Fatalf("producingFrame defer did not skip Surface.Render: renderCnt=%d", gpuBE.surfaces[0].renderCnt)
					}
					if fw.requestFrameCnt != reqBefore {
						t.Fatalf("producingFrame defer requested another frame: %d -> %d", reqBefore, fw.requestFrameCnt)
					}

				case "drainingUnmounts":
					show := NewState(true)
					_, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(cx *Cx) Element {
						if !show.Get(cx) {
							return Div()
						}
						return Mount(func(*InitContext) *probeComp {
							return &probeComp{
								unmountFn: func() {
									if !triggered {
										triggered = true
										plat.getAppHandler().Terminate()
										assertDeferredInPlace(a, gpuBE.surfaces[0])
									}
								},
							}
						})
					}))
					if err != nil {
						return err
					}
					fw.h.Frame(platform.FrameInfo{})
					show.Set(false)
					rendersBefore := gpuBE.surfaces[0].renderCnt
					fw.h.Frame(platform.FrameInfo{})
					if gpuBE.surfaces[0].renderCnt != rendersBefore {
						t.Fatalf("drainingUnmounts defer did not skip Surface.Render: %d -> %d", rendersBefore, gpuBE.surfaces[0].renderCnt)
					}

				case "finalizingWinDepth":
					a.SetQuitOnLastWindowClosed(false)
					w1, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					_, err = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					surf2 := gpuBE.surfaces[1]
					hook := &realTestAgentHook{
						onRemoved: func(any) {
							if !triggered {
								triggered = true
								plat.getAppHandler().Terminate()
								assertDeferredInPlace(a, surf2)
							}
						},
					}
					if _, herr := corebridge.AppBridge(a).AttachAgentHook(hook); herr != nil {
						return herr
					}
					w1.Close()

				case "phaseBuild":
					_, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					a.withPhase(phaseBuild, func() {
						triggered = true
						plat.getAppHandler().Terminate()
						assertDeferredInPlace(a, gpuBE.surfaces[0])
					})

				case "verifyReadOnly":
					_, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					a.withVerifyReadOnly(&verifyReadContext{app: a}, func() {
						triggered = true
						plat.getAppHandler().Terminate()
						assertDeferredInPlace(a, gpuBE.surfaces[0])
					})

				case "windowRun":
					w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					w.Run(func(*Cx) {
						triggered = true
						plat.getAppHandler().Terminate()
						assertDeferredInPlace(a, gpuBE.surfaces[0])
					})

				case "pointerOnClick":
					_, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().
						Style(NewStyle().Width(200).Height(120).Build()).
						OnClick(func(*Cx) {
							triggered = true
							plat.getAppHandler().Terminate()
							assertDeferredInPlace(a, gpuBE.surfaces[0])
						}))
					if err != nil {
						return err
					}
					fw.h.Frame(platform.FrameInfo{})
					fw.h.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, Primary: true, X: 20, Y: 20})
					fw.h.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, Primary: true, X: 20, Y: 20})

				case "onCloseRequest":
					_, err := a.OpenWindow(WindowOptions{
						Width:  200,
						Height: 120,
						OnCloseRequest: func(*Cx) bool {
							triggered = true
							plat.getAppHandler().Terminate()
							assertDeferredInPlace(a, gpuBE.surfaces[0])
							return false
						},
					}, Div())
					if err != nil {
						return err
					}
					if fw.h.CloseRequested() {
						t.Fatal("OnCloseRequest returned false but CloseRequested returned true")
					}

				case "onClosed":
					w, err := a.OpenWindow(WindowOptions{
						Width:  200,
						Height: 120,
						OnClosed: func() {
							triggered = true
							plat.getAppHandler().Terminate()
							assertDeferredInPlace(a, nil)
						},
					}, Div())
					if err != nil {
						return err
					}
					w.Close()
					// D4674: handleClosed MUST NOT release GPU eagerly once terminate is deferred;
					// GPU/raster/App teardown is owned solely by top-level onPlatformShutdownHook.
					h := a.host.Load()
					if gpuBE.closeCnt != 0 || h.raster == nil || !a.isAlive() || h.stopPhaseValue() != hostTerminateDeferred {
						t.Fatalf("onClosed Terminate triggered premature GPU/App teardown: gpuClose=%d raster=%v alive=%v stopPhase=%v",
							gpuBE.closeCnt, h.raster != nil, a.isAlive(), h.stopPhaseValue())
					}

				case "realWinClosingOnActiveChange":
					w, err := a.OpenWindow(WindowOptions{
						Width:  200,
						Height: 120,
						OnActiveChange: func(_ *Cx, active bool) {
							if !active && !triggered {
								triggered = true
								plat.getAppHandler().Terminate()
								assertDeferredInPlace(a, gpuBE.surfaces[0])
							}
						},
					}, Div())
					if err != nil {
						return err
					}
					fw.h.FocusChanged(true)
					w.Close()
					if gpuBE.closeCnt != 0 || !a.isAlive() {
						t.Fatalf("realWinClosing Terminate tore down GPU/App prematurely: gpuClose=%d alive=%v", gpuBE.closeCnt, a.isAlive())
					}

				case "newWindow":
					plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
						fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
						triggered = true
						plat.getAppHandler().Terminate()
						assertDeferredInPlace(a, nil)
						return fw, nil
					}
					if _, oerr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div()); !errors.Is(oerr, errWindowClosedDuringOpen) {
						t.Fatalf("NewWindow Terminate err = %v, want errWindowClosedDuringOpen", oerr)
					}
					if gpuBE.closeCnt != 0 || !a.isAlive() {
						t.Fatalf("NewWindow Terminate tore down GPU/App prematurely: gpuClose=%d alive=%v", gpuBE.closeCnt, a.isAlive())
					}

				case "newSurface":
					gpuBE.configureSurf = func(*fakeRenderSurface) {
						triggered = true
						plat.getAppHandler().Terminate()
						assertDeferredInPlace(a, nil)
					}
					if _, oerr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div()); !errors.Is(oerr, errWindowClosedDuringOpen) {
						t.Fatalf("newSurface Terminate err = %v, want errWindowClosedDuringOpen", oerr)
					}
					gpuBE.configureSurf = nil
					if gpuBE.closeCnt != 0 || !a.isAlive() {
						t.Fatalf("newSurface Terminate tore down GPU/App prematurely: gpuClose=%d alive=%v", gpuBE.closeCnt, a.isAlive())
					}

				case "surfaceClose":
					a.SetQuitOnLastWindowClosed(false)
					w1, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					_, err = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					surf2 := gpuBE.surfaces[1]
					gpuBE.surfaces[0].onClose = func() {
						triggered = true
						plat.getAppHandler().Terminate()
						assertDeferredInPlace(a, surf2)
					}
					w1.Close()

				case "surfaceAbandon":
					a.SetQuitOnLastWindowClosed(false)
					var winSeq int
					plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
						winSeq++
						fw = &fakeRealWindow{
							plat:           plat,
							opts:           opts,
							h:              h,
							width:          opts.Width,
							height:         opts.Height,
							scale:          1,
							target:         platform.SurfaceTarget{Kind: platform.SurfaceXlib},
							holdDestroyNil: winSeq == 1,
						}
						return fakeRealWindowExtended{fw}, nil
					}
					w1, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					_, err = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					surf2 := gpuBE.surfaces[1]
					gpuBE.surfaces[0].onAbandon = func() {
						triggered = true
						plat.getAppHandler().Terminate()
						assertDeferredInPlace(a, surf2)
					}
					w1.Close()

				case "onWindowAdded":
					hook := &realTestAgentHook{
						onAdded: func(any) {
							if !triggered {
								triggered = true
								plat.getAppHandler().Terminate()
								assertDeferredInPlace(a, gpuBE.surfaces[0])
							}
						},
					}
					if _, herr := corebridge.AppBridge(a).AttachAgentHook(hook); herr != nil {
						return herr
					}
					if _, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div()); err != nil {
						return err
					}

				case "inFrameOrWorkTx":
					w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					w.host.beginTx()
					if !a.hasAnyWindowInTx() {
						deferredAssertErr = errors.New("beginTx did not mark hasAnyWindowInTx")
					}
					triggered = true
					plat.getAppHandler().Terminate()
					assertDeferredInPlace(a, gpuBE.surfaces[0])
					w.host.endTx(true)

				case "nestedTxFocusInOnActiveChange":
					var w *Window
					w, err := a.OpenWindow(WindowOptions{
						Width:  200,
						Height: 120,
						OnActiveChange: func(_ *Cx, active bool) {
							if active && !triggered {
								triggered = true
								// Nested FocusChanged(false) enters/exits inner beginTx/endTx.
								// Outer txDepth MUST remain 1 and hostCallbackDepth MUST be 2
								// (1 from outer handleFocusChanged beginTx + 1 from notifyOnActiveChange).
								fw.h.FocusChanged(false)
								if w.host.txDepth != 1 || a.host.Load().hostCallbackDepth != 2 {
									deferredAssertErr = errors.New("nested endTx/notifyOnActiveChange depth mismatch")
									return
								}
								plat.getAppHandler().Terminate()
								assertDeferredInPlace(a, gpuBE.surfaces[0])
							}
						},
					}, Div())
					if err != nil {
						return err
					}
					fw.h.FocusChanged(true)

				case "directNotifyOnActiveChangeNoTx":
					// P2-1: Invoke notifyOnActiveChange directly with txDepth == 0 to prove
					// headless.go hostCallbackDepth guard independently protects OnActiveChange.
					var w *Window
					w, err := a.OpenWindow(WindowOptions{
						Width:  200,
						Height: 120,
						OnActiveChange: func(_ *Cx, active bool) {
							if active && !triggered {
								triggered = true
								if w.host.txDepth != 0 || a.host.Load().hostCallbackDepth != 1 {
									deferredAssertErr = errors.New("direct notifyOnActiveChange missing independent hostCallbackDepth")
									return
								}
								plat.getAppHandler().Terminate()
								assertDeferredInPlace(a, gpuBE.surfaces[0])
							}
						},
					}, Div())
					if err != nil {
						return err
					}
					w.notifyOnActiveChange(true)

				case "nestedFocusInFrameAndFatalModal":
					w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					fw.h.FocusChanged(true)
					surf := gpuBE.surfaces[0]
					surf.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("modal-fatal-lost"))
					}
					plat.onShowFatal = func(_, _ string) {
						triggered = true
						// Simulate OS modal dialog stealing focus synchronously while outer handleFrame holds txDepth == 1.
						fw.h.FocusChanged(false)
						if w.host.txDepth != 1 || a.host.Load().hostCallbackDepth != 2 {
							deferredAssertErr = errors.New("nested FocusChanged inside ShowFatalMessage cleared outer frame depth")
							return
						}
						plat.getAppHandler().Terminate()
						assertDeferredInPlace(a, surf)
					}
					fw.h.Frame(platform.FrameInfo{})

				case "closedWinTxAndFatalModalWithSibling":
					// P1-1: Failing window w1 closes inside ShowFatalMessage (removing w1 from a.windows)
					// while sibling w2 remains open; App-level hostCallbackDepth (mirrored by beginTx and
					// ShowFatalMessage) must keep Terminate() deferred until onPlatformShutdownHook.
					var fws []*fakeRealWindow
					plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
						wfw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
						fws = append(fws, wfw)
						return wfw, nil
					}
					w1, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					w2, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					surf1, surf2 := gpuBE.surfaces[0], gpuBE.surfaces[1]
					surf1.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("closed-win-modal-lost"))
					}
					plat.onShowFatal = func(_, _ string) {
						triggered = true
						w1.Close()
						if !w1.Closed() || w2.Closed() || a.host.Load().hostCallbackDepth != 2 {
							deferredAssertErr = errors.New("closedWinTxAndFatalModalWithSibling state/depth mismatch")
							return
						}
						plat.getAppHandler().Terminate()
						assertDeferredInPlace(a, surf2)
					}
					fws[0].h.Frame(platform.FrameInfo{})

				case "zeroWindowGPUClose":
					a.SetQuitOnLastWindowClosed(false)
					w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					gpuBE.onClose = func() {
						triggered = true
						h := a.host.Load()
						if h.gpuOpDepth != 1 {
							deferredAssertErr = errors.New("zeroWindowGPUClose missing gpuOpDepth guard")
							return
						}
						plat.getAppHandler().Terminate()
						if h.raster == nil || a.fonts.sys == nil || !a.isAlive() || h.stopPhaseValue() != hostTerminateDeferred || plat.quitCalls.Load() < 1 {
							deferredAssertErr = errors.New("zeroWindowGPUClose Terminate did not defer cleanly")
						}
					}
					w.Close()
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatform: %v", err)
			}
			if !triggered {
				t.Fatalf("phase %s did not trigger Terminate", phase)
			}
			if deferredAssertErr != nil {
				t.Fatalf("phase %s deferred assertion failed: %v", phase, deferredAssertErr)
			}
			// After Run returns through onPlatformShutdownHook, canonical shutdownSync must have finished completely.
			if gpuBE.closeCnt != 1 {
				t.Fatalf("phase %s final gpu closeCnt = %d, want 1", phase, gpuBE.closeCnt)
			}
			for i, s := range gpuBE.surfaces {
				if phase == "surfaceAbandon" && i == 0 {
					if s.abandonCnt != 1 || s.closeCnt != 0 {
						t.Fatalf("phase %s surface[0] abandon=%d close=%d, want 1/0", phase, s.abandonCnt, s.closeCnt)
					}
					continue
				}
				if s.closeCnt != 1 || s.abandonCnt != 0 {
					t.Fatalf("phase %s surface[%d] close=%d abandon=%d, want 1/0", phase, i, s.closeCnt, s.abandonCnt)
				}
			}
			if app.fonts.sys != nil || app.isAlive() {
				t.Fatalf("phase %s final app state fonts=%v alive=%v, want nil/false", phase, app.fonts.sys, app.isAlive())
			}
		})
	}
}

// Anchor #4: OnWindowRemoved reentrant OpenWindow advances winOpenGen + quitOnLast=false GPU release/rebuild.
func TestRealAppZeroWindowGPUReleaseWinOpenGen(t *testing.T) {
	plat := newFakeRealPlatform()
	var backends []*fakeGPUBackend
	openGPU := func() (gpuBackend, error) {
		b := &fakeGPUBackend{}
		backends = append(backends, b)
		return b, nil
	}

	app := NewApp()
	err := app.runWithPlatform(plat, openGPU, func(a *App) error {
		w1, err := a.OpenWindow(WindowOptions{Title: "W1", Width: 200, Height: 120}, Div())
		if err != nil {
			return err
		}
		var w2 *Window
		reopened := false
		hook := &realTestAgentHook{
			onRemoved: func(any) {
				if !reopened {
					reopened = true
					w2, err = a.OpenWindow(WindowOptions{Title: "W2", Width: 220, Height: 140}, Div())
					if err != nil {
						t.Fatalf("reentrant OpenWindow: %v", err)
					}
				}
			},
		}
		if _, herr := corebridge.AppBridge(a).AttachAgentHook(hook); herr != nil {
			return herr
		}

		// Closing w1 reentrantly opens w2 inside OnWindowRemoved; GPU must NOT be released and Quit must NOT fire.
		w1.Close()
		if w2 == nil || len(a.Windows()) != 1 || backends[0].closeCnt != 0 || plat.quitCalls.Load() != 0 {
			t.Fatalf("winOpenGen guard failed: w2=%v wins=%d gpuClose=%d quit=%d",
				w2, len(a.Windows()), backends[0].closeCnt, plat.quitCalls.Load())
		}

		// SetQuitOnLastWindowClosed(false): closing w2 releases GPU/raster without quitting, next OpenWindow rebuilds GPU.
		a.SetQuitOnLastWindowClosed(false)
		w2.Close()
		if len(a.Windows()) != 0 || backends[0].closeCnt != 1 || plat.quitCalls.Load() != 0 || a.host.Load().raster != nil {
			t.Fatalf("quitOnLast=false zero-window release mismatch: wins=%d gpuClose=%d quit=%d raster=%v",
				len(a.Windows()), backends[0].closeCnt, plat.quitCalls.Load(), a.host.Load().raster)
		}

		// Reopen lazily recreates GPU backend #2 and rasterizer.
		w3, err := a.OpenWindow(WindowOptions{Title: "W3", Width: 180, Height: 100}, Div())
		if err != nil {
			return err
		}
		if len(backends) != 2 || a.host.Load().raster == nil {
			t.Fatalf("lazy GPU rebuild failed: backends=%d raster=%v", len(backends), a.host.Load().raster)
		}

		// Re-enable quitOnLast=true and close last window -> releases GPU #2 and triggers Quit().
		a.SetQuitOnLastWindowClosed(true)
		w3.Close()
		if backends[1].closeCnt != 1 || plat.quitCalls.Load() != 1 {
			t.Fatalf("quitOnLast=true close mismatch: gpuClose=%d quit=%d", backends[1].closeCnt, plat.quitCalls.Load())
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}

	// P1-3: Single-window close inside sibling OnUnmount(A) preserves strict
	// OnUnmount(A) -> OnUnmount(B) -> OnWindowRemoved -> OnClosed order,
	// releases GPU/raster, and honors quitOnLast via windowDestroyHooks.afterFinalize.
	t.Run("CloseInsideSiblingOnUnmountStrictOrderAndGPURelease", func(t *testing.T) {
		plat2 := newFakeRealPlatform()
		gpuBE2 := &fakeGPUBackend{}
		var fw2 *fakeRealWindow
		plat2.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw2 = &fakeRealWindow{plat: plat2, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw2, nil
		}

		var events []string
		app2 := NewApp()
		hook2 := &realTestAgentHook{
			onRemoved: func(any) {
				events = append(events, "OnWindowRemoved")
			},
		}
		if _, err := corebridge.AppBridge(app2).AttachAgentHook(hook2); err != nil {
			t.Fatalf("AttachAgentHook: %v", err)
		}

		var closeTimeState realWinState
		var rasterNilAfterUnmount bool
		var gpuCloseAfterUnmount int
		var quitAfterUnmount int32
		err := app2.runWithPlatform(plat2, func() (gpuBackend, error) { return gpuBE2, nil }, func(a *App) error {
			show := NewState(true)
			var w *Window
			var werr error
			w, werr = a.OpenWindow(WindowOptions{
				Width:  200,
				Height: 120,
				OnClosed: func() {
					events = append(events, "OnClosed")
				},
			}, Func(func(cx *Cx) Element {
				if !show.Get(cx) {
					return Div()
				}
				// Unmount runs in reverse sibling order (last child first), so place B
				// before A to trigger w.Close() during the first sibling OnUnmount(A)
				// and verify sibling OnUnmount(B) still completes before OnWindowRemoved/OnClosed.
				return Column(
					Mount(func(*InitContext) *probeComp {
						return &probeComp{
							unmountFn: func() {
								events = append(events, "OnUnmount(B)")
							},
						}
					}),
					Mount(func(*InitContext) *probeComp {
						return &probeComp{
							unmountFn: func() {
								events = append(events, "OnUnmount(A)")
								w.Close()
								// While drainingUnmounts is still active, wh.state must remain realWinClosing.
								closeTimeState = w.host.state
							},
						}
					}),
				)
			}))
			if werr != nil {
				return werr
			}
			fw2.h.Frame(platform.FrameInfo{})
			show.Set(false)
			fw2.h.Frame(platform.FrameInfo{})
			rasterNilAfterUnmount = a.host.Load().raster == nil
			gpuCloseAfterUnmount = gpuBE2.closeCnt
			quitAfterUnmount = plat2.quitCalls.Load()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		wantOrder := []string{"OnUnmount(A)", "OnUnmount(B)", "OnWindowRemoved", "OnClosed"}
		if !slices.Equal(events, wantOrder) {
			t.Fatalf("OnUnmount close order = %v, want %v", events, wantOrder)
		}
		if closeTimeState != realWinClosing {
			t.Fatalf("wh.state immediately after w.Close() inside OnUnmount = %v, want realWinClosing", closeTimeState)
		}
		if gpuCloseAfterUnmount != 1 || gpuBE2.closeCnt != 1 || !rasterNilAfterUnmount || quitAfterUnmount < 1 {
			t.Fatalf("OnUnmount close final state mismatch: gpuCloseAfter=%d finalGpuClose=%d rasterNil=%v quit=%d",
				gpuCloseAfterUnmount, gpuBE2.closeCnt, rasterNilAfterUnmount, quitAfterUnmount)
		}
	})

	// P1-2: OnUnmount(A) closes w1 while sibling OnUnmount(B) opens and closes a temp window w2;
	// beforeRemoveWindow refreshes snapGen so zero-window GPU release & quitOnLast still fire.
	t.Run("CloseInsideOnUnmountWithSiblingTempWindowOpenClose", func(t *testing.T) {
		plat3 := newFakeRealPlatform()
		gpuBE3 := &fakeGPUBackend{}
		var fws []*fakeRealWindow
		plat3.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{plat: plat3, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			fws = append(fws, fw)
			return fw, nil
		}

		var remainingWins int
		var gpuCloseAfter int
		var rasterNilAfter bool
		var quitAfter int32
		app3 := NewApp()
		err := app3.runWithPlatform(plat3, func() (gpuBackend, error) { return gpuBE3, nil }, func(a *App) error {
			show := NewState(true)
			var w1 *Window
			var werr error
			w1, werr = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(cx *Cx) Element {
				if !show.Get(cx) {
					return Div()
				}
				return Column(
					Mount(func(*InitContext) *probeComp {
						return &probeComp{
							unmountFn: func() {
								// Sibling OnUnmount(B) opens and closes temporary window w2.
								w2, err := a.OpenWindow(WindowOptions{Width: 160, Height: 100}, Div())
								if err != nil {
									t.Fatalf("temp OpenWindow in OnUnmount(B): %v", err)
								}
								w2.Close()
							},
						}
					}),
					Mount(func(*InitContext) *probeComp {
						return &probeComp{
							unmountFn: func() {
								// First sibling OnUnmount(A) closes w1.
								w1.Close()
							},
						}
					}),
				)
			}))
			if werr != nil {
				return werr
			}
			fws[0].h.Frame(platform.FrameInfo{})
			show.Set(false)
			fws[0].h.Frame(platform.FrameInfo{})
			remainingWins = len(a.Windows())
			gpuCloseAfter = gpuBE3.closeCnt
			rasterNilAfter = a.host.Load().raster == nil
			quitAfter = plat3.quitCalls.Load()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if remainingWins != 0 || gpuCloseAfter != 1 || gpuBE3.closeCnt != 1 || !rasterNilAfter || quitAfter < 1 {
			t.Fatalf("OnUnmount temp-window close leaked GPU/quit: wins=%d gpuCloseAfter=%d finalGpu=%d rasterNil=%v quit=%d",
				remainingWins, gpuCloseAfter, gpuBE3.closeCnt, rasterNilAfter, quitAfter)
		}
	})
}

// Anchor #5: Pre-Run App.Post drain + coalesced plat.Post wakeup pump + postMu shutdown linearization under -race.
func TestRealAppPreRunPostDrainAndPostMuLinearization(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}

	var preRunOrder []int
	app := NewApp()

	// Enqueue posts BEFORE Run attaches the host.
	if !app.Post(func() { preRunOrder = append(preRunOrder, 1) }) {
		t.Fatal("pre-run Post(1) rejected")
	}
	if !app.Post(func() { preRunOrder = append(preRunOrder, 2) }) {
		t.Fatal("pre-run Post(2) rejected")
	}

	var bgRan atomic.Int32
	var bgDropped atomic.Int32
	var bgAccepted atomic.Int32

	plat.runLoopDriver = func(p *fakeRealPlatform, ready func()) error {
		ready()
		// Burst concurrent App.Post calls from background goroutines to verify
		// plat.Post coalescing pump and race-free drain.
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				for range 25 {
					if app.Post(func() { bgRan.Add(1) }) {
						bgAccepted.Add(1)
					}
				}
			})
		}
		wg.Wait()
		p.drainPosts()

		// Now race background PostWithDrop against shutdownSync() via Terminate.
		stopCh := make(chan struct{})
		var raceWG sync.WaitGroup
		for range 4 {
			raceWG.Go(func() {
				for range 500 {
					select {
					case <-stopCh:
						return
					default:
					}
					if app.postExternalIfAliveWithDrop(
						func() { bgRan.Add(1) },
						func() { bgDropped.Add(1) },
					) {
						bgAccepted.Add(1)
					}
					time.Sleep(50 * time.Microsecond)
				}
			})
		}
		// Drain a single batch while background goroutines are actively posting,
		// then tear down atomically mid-flight.
		for range 3 {
			p.mu.Lock()
			batch := p.posts
			p.posts = nil
			p.mu.Unlock()
			for _, fn := range batch {
				if fn != nil {
					fn()
				}
			}
			time.Sleep(time.Millisecond)
		}
		p.getAppHandler().Terminate()
		close(stopCh)
		raceWG.Wait()
		return nil
	}

	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		if !slices.Equal(preRunOrder, []int{1, 2}) {
			t.Fatalf("pre-run posts not drained before setup: got %v, want [1 2]", preRunOrder)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
	if app.Post(func() {}) {
		t.Fatal("Post after shutdown must return false")
	}
	// Linearization invariant: every accepted item either executed OR received onDrop.
	if got := bgRan.Load() + bgDropped.Load(); got != bgAccepted.Load() {
		t.Fatalf("Post linearization lost items: ran=%d dropped=%d sum=%d accepted=%d",
			bgRan.Load(), bgDropped.Load(), got, bgAccepted.Load())
	}
	if bgRan.Load() < 100 {
		t.Fatalf("expected at least 100 burst posts executed, got %d", bgRan.Load())
	}
}

// Anchor #6: Root Func State.Set (isRoot), SetTheme, SetLayoutDirection wake + inFrameOrWorkTx coalescing + 0 idle wakes.
func TestRealWindowRootInvalidateAndThemeDirectionWake(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}

	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		rootSig := NewState(1)
		childSig := NewState(10)
		w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(cx *Cx) Element {
			_ = rootSig.Get(cx)
			return Div(Func(func(cx *Cx) Element {
				_ = childSig.Get(cx)
				return Div()
			}))
		}))
		if err != nil {
			return err
		}

		// Initial frame consumes the open request and settles with 0 idle wakes.
		fw.h.Frame(platform.FrameInfo{})
		req := fw.requestFrameCnt

		// Second idle frame must produce 0 wakes and 0 extra GPU renders.
		renders := gpuBE.surfaces[0].renderCnt
		fw.h.Frame(platform.FrameInfo{})
		if fw.requestFrameCnt != req || gpuBE.surfaces[0].renderCnt != renders {
			t.Fatalf("idle frame caused spurious wake/render: req=%d->%d renders=%d->%d",
				req, fw.requestFrameCnt, renders, gpuBE.surfaces[0].renderCnt)
		}

		// Root Func State.Set (isRoot) wakes native RequestFrame exactly once.
		rootSig.Set(2)
		if fw.requestFrameCnt != req+1 {
			t.Fatalf("root State.Set did not wake: req=%d, want %d", fw.requestFrameCnt, req+1)
		}
		fw.h.Frame(platform.FrameInfo{})
		req = fw.requestFrameCnt

		// Child subscriber State.Set wakes native RequestFrame.
		childSig.Set(11)
		if fw.requestFrameCnt != req+1 {
			t.Fatalf("child State.Set did not wake: req=%d, want %d", fw.requestFrameCnt, req+1)
		}
		fw.h.Frame(platform.FrameInfo{})
		req = fw.requestFrameCnt

		// App.SetTheme wakes native RequestFrame.
		a.SetTheme(DarkTheme())
		if fw.requestFrameCnt != req+1 {
			t.Fatalf("App.SetTheme did not wake: req=%d, want %d", fw.requestFrameCnt, req+1)
		}
		fw.h.Frame(platform.FrameInfo{})
		req = fw.requestFrameCnt

		// App.SetLayoutDirection wakes native RequestFrame.
		a.SetLayoutDirection(LayoutDirectionRightToLeft)
		if fw.requestFrameCnt != req+1 {
			t.Fatalf("App.SetLayoutDirection did not wake: req=%d, want %d", fw.requestFrameCnt, req+1)
		}
		fw.h.Frame(platform.FrameInfo{})
		req = fw.requestFrameCnt

		// Multiple mutations inside txDepth > 0 suppress intermediate RequestFrame calls;
		// per G-P0-1, a synchronous handleFrame arriving while txDepth > 0 defers instead
		// of running a nested frame, so only the outermost endTx flushes 1 RequestFrame.
		w.host.beginTx()
		rootSig.Set(3)
		childSig.Set(12)
		a.SetTheme(LightTheme())
		if fw.requestFrameCnt != req {
			t.Fatalf("txDepth > 0 did not suppress intermediate RequestFrame: %d != %d", fw.requestFrameCnt, req)
		}
		rendersBeforeNested := gpuBE.surfaces[0].renderCnt
		fw.h.Frame(platform.FrameInfo{})
		if gpuBE.surfaces[0].renderCnt != rendersBeforeNested || fw.requestFrameCnt != req {
			t.Fatalf("reentrant Frame while txDepth > 0 must defer without rendering or flushing: renders=%d->%d req=%d->%d",
				rendersBeforeNested, gpuBE.surfaces[0].renderCnt, req, fw.requestFrameCnt)
		}
		w.host.endTx(true)
		if fw.requestFrameCnt != req+1 {
			t.Fatalf("outer endTx did not flush deferred wake after reentrant Frame: got %d, want %d", fw.requestFrameCnt, req+1)
		}
		fw.h.Frame(platform.FrameInfo{})
		if gpuBE.surfaces[0].renderCnt != rendersBeforeNested+1 {
			t.Fatalf("top-level Frame after endTx did not present: renders=%d, want %d", gpuBE.surfaces[0].renderCnt, rendersBeforeNested+1)
		}
		req = fw.requestFrameCnt

		// Nested beginTx/endTx keeps suppressing RequestFrame until outermost endTx.
		w.host.beginTx()
		w.host.beginTx()
		rootSig.Set(5)
		w.host.endTx(true)
		if fw.requestFrameCnt != req {
			t.Fatalf("inner endTx flushed RequestFrame while outer txDepth > 0: got %d, want %d", fw.requestFrameCnt, req)
		}
		w.host.endTx(true)
		if fw.requestFrameCnt != req+1 {
			t.Fatalf("outer endTx did not coalesce to 1 RequestFrame: got %d, want %d", fw.requestFrameCnt, req+1)
		}
		fw.h.Frame(platform.FrameInfo{})
		req = fw.requestFrameCnt

		// P2-2(a) + G-P0-1: Starting from needsDeferredWake == false inside txDepth > 0,
		// a reentrant Frame(ContentLost: true) defers via onNeedsFrame (setting
		// needsDeferredWake without rendering) so outermost endTx emits 1 RequestFrame,
		// and a due timer advancing during the subsequent top-level Render schedules
		// the follow-up RequestFrame cleanly.
		w.pipeline.manualClock = true
		w.pipeline.now = time.Unix(1000, 0)
		w.Run(func(cx *Cx) {
			cx.After(10*time.Millisecond, func(*Cx) {})
		})
		if w.host.needsDeferredWake || fw.requestFrameCnt != req {
			t.Fatalf("future timer unexpectedly woke before deadline: deferred=%v req=%d->%d",
				w.host.needsDeferredWake, req, fw.requestFrameCnt)
		}
		w.host.beginTx()
		if w.host.needsDeferredWake {
			t.Fatal("expected needsDeferredWake == false before reentrant Frame")
		}
		rendersBeforeDue := gpuBE.surfaces[0].renderCnt
		fw.h.Frame(platform.FrameInfo{ContentLost: true})
		if gpuBE.surfaces[0].renderCnt != rendersBeforeDue || fw.requestFrameCnt != req || !w.host.needsDeferredWake {
			t.Fatalf("reentrant Frame inside txDepth > 0 mismatch: renders=%d->%d req=%d->%d deferred=%v",
				rendersBeforeDue, gpuBE.surfaces[0].renderCnt, req, fw.requestFrameCnt, w.host.needsDeferredWake)
		}
		w.host.endTx(true)
		if fw.requestFrameCnt != req+1 {
			t.Fatalf("outer endTx did not flush deferred Frame wake: got %d, want %d", fw.requestFrameCnt, req+1)
		}
		req = fw.requestFrameCnt
		gpuBE.surfaces[0].onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
			w.pipeline.now = w.pipeline.now.Add(10 * time.Millisecond)
			return nil
		}
		fw.h.Frame(platform.FrameInfo{})
		gpuBE.surfaces[0].onRender = nil
		if gpuBE.surfaces[0].renderCnt != rendersBeforeDue+1 || fw.requestFrameCnt != req+1 {
			t.Fatalf("top-level Frame due-timer wake mismatch: renders=%d->%d req=%d->%d",
				rendersBeforeDue, gpuBE.surfaces[0].renderCnt, req, fw.requestFrameCnt)
		}

		// QuitRequested delegates to Quit (D4668 Q3=A).
		plat.getAppHandler().QuitRequested()
		if plat.quitCalls.Load() < 1 {
			t.Fatal("QuitRequested did not call Quit")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

// P1-6 & P2-3: Single platform authority (App.plat / Window.plat) with race-safe rebind + Activate/Hide closed re-check.
func TestRealHostSinglePlatformAuthorityAndRebindRace(t *testing.T) {
	p1 := newFakeRealPlatform()
	p2 := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}

	app := NewApp()
	err := app.runWithPlatform(p1, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		a.SetQuitOnLastWindowClosed(false)

		// Stress concurrent attachPlatform writes against cross-goroutine Quit/Post reads under -race.
		var raceWG sync.WaitGroup
		stopRace := make(chan struct{})
		for range 4 {
			raceWG.Go(func() {
				for {
					select {
					case <-stopRace:
						return
					default:
						a.Quit()
						a.Post(func() {})
					}
				}
			})
		}
		for range 30 {
			a.attachPlatform(p2)
			a.attachPlatform(p1)
		}
		close(stopRace)
		raceWG.Wait()

		// Final rebind to p2: subsequent Quit and Post wakeups MUST hit p2 only, never p1.
		a.attachPlatform(p2)
		a.host.Load().drainUIPump()
		p1QuitsBefore := p1.quitCalls.Load()
		p2QuitsBefore := p2.quitCalls.Load()
		p2.mu.Lock()
		p2PostsBefore := p2.postCalls
		p2.mu.Unlock()

		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				for range 20 {
					a.Quit()
					a.Post(func() {})
				}
			})
		}
		a.Quit()
		wg.Wait()

		if p1.quitCalls.Load() != p1QuitsBefore {
			t.Fatalf("rebound App.Quit still called old platform p1: %d -> %d", p1QuitsBefore, p1.quitCalls.Load())
		}
		if p2.quitCalls.Load() <= p2QuitsBefore {
			t.Fatalf("rebound App.Quit did not call new platform p2: %d -> %d", p2QuitsBefore, p2.quitCalls.Load())
		}
		p2.mu.Lock()
		p2PostsAfter := p2.postCalls
		p2.mu.Unlock()
		if p2PostsAfter <= p2PostsBefore {
			t.Fatalf("rebound App.Post wake did not target new platform p2: %d -> %d", p2PostsBefore, p2PostsAfter)
		}

		// Window-level single authority: Window.Activate / Hide / Close / RequestFrame share w.plat.
		var fw *fakeRealWindow
		p2.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: p2, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}
		w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
		if err != nil {
			return err
		}
		if w.plat != fw {
			t.Fatalf("w.plat mismatch: got %v, want %v", w.plat, fw)
		}
		w.Hide()
		w.Activate()
		if fw.hideCnt != 1 || fw.activateCnt != 1 {
			t.Fatalf("w.plat hide/activate counts = (%d, %d), want (1, 1)", fw.hideCnt, fw.activateCnt)
		}
		w.Close()
		if fw.closeCnt != 1 {
			t.Fatalf("w.plat closeCnt = %d, want 1", fw.closeCnt)
		}

		// P2-3: Window.Hide() skips w.plat.Hide() if w.hide() synchronously closes the window.
		var fwHideClose *fakeRealWindow
		p2.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fwHideClose = &fakeRealWindow{plat: p2, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fwHideClose, nil
		}
		var wHide *Window
		wHide, err = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build()).
			OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerCancel && wHide != nil {
					wHide.Close()
				}
				return true
			}))
		if err != nil {
			return err
		}
		fwHideClose.h.Frame(platform.FrameInfo{})
		fwHideClose.h.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, Primary: true, X: 20, Y: 20})
		wHide.Hide()
		if !wHide.Closed() || fwHideClose.hideCnt != 0 {
			t.Fatalf("Window.Hide after sync close in hide(): closed=%v hideCnt=%d, want true/0", wHide.Closed(), fwHideClose.hideCnt)
		}

		// P2-3: Window.Activate() skips w.plat.Activate() if w.show() synchronously closes the window.
		var fwActClose *fakeRealWindow
		p2.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fwActClose = &fakeRealWindow{plat: p2, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fwActClose, nil
		}
		var wAct *Window
		wAct, err = a.OpenWindow(WindowOptions{Width: 200, Height: 120, Hidden: true}, Div())
		if err != nil {
			return err
		}
		wAct.setOnNeedsFrame(func() {
			wAct.Close()
		})
		wAct.Activate()
		if !wAct.Closed() || fwActClose.activateCnt != 0 {
			t.Fatalf("Window.Activate after sync close in show(): closed=%v activateCnt=%d, want true/0", wAct.Closed(), fwActClose.activateCnt)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

type syncSetSizeRealWindow struct {
	*fakeRealWindow
	onSetSize func(w, h float32)
	onSize    func() (float32, float32, float32)
	onTarget  func() platform.SurfaceTarget
	onClose   func()
}

var _ platform.GeometryWindow = (*syncSetSizeRealWindow)(nil)

func (w *syncSetSizeRealWindow) State() platform.WindowState { return platform.WindowStateNormal }
func (w *syncSetSizeRealWindow) NormalSize() (float32, float32) {
	return w.width, w.height
}
func (w *syncSetSizeRealWindow) SetMaximized(bool)  {}
func (w *syncSetSizeRealWindow) SetFullScreen(bool) {}
func (w *syncSetSizeRealWindow) Placement() string  { return "" }
func (w *syncSetSizeRealWindow) SetSize(width, height float32) {
	w.width, w.height = width, height
	if w.onSetSize != nil {
		w.onSetSize(width, height)
	}
}

type r1TriggerEffectComp struct{}

func (r1TriggerEffectComp) Build(*Cx) Element { return Div() }
func (w *syncSetSizeRealWindow) Size() (float32, float32, float32) {
	if w.onSize != nil {
		return w.onSize()
	}
	return w.fakeRealWindow.Size()
}
func (w *syncSetSizeRealWindow) Target() platform.SurfaceTarget {
	if w.onTarget != nil {
		return w.onTarget()
	}
	return w.fakeRealWindow.Target()
}
func (w *syncSetSizeRealWindow) Close() {
	if w.onClose != nil {
		w.onClose()
	}
	w.fakeRealWindow.Close()
}

// TestR1RealWindowReentrantFrameDefersWithoutPanic verifies P0-1:
// synchronous platform Handler.Frame() arriving during Window.Run, cross-window
// Effect/OnTimer, or active Surface.Render defers via onNeedsFrame() with 0
// panics and 0 nested renders, then presents cleanly on the next top-level Frame.
func TestR1RealWindowReentrantFrameDefersWithoutPanic(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}
	var winWraps []*syncSetSizeRealWindow
	var syncSetSizeCalls int
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		sw := &syncSetSizeRealWindow{fakeRealWindow: fw}
		sw.onSetSize = func(width, height float32) {
			syncSetSizeCalls++
			// Mimic Darwin/Win32 synchronous live-resize firing Resized + Frame inside SetSize.
			fw.h.Resized(width, height, fw.scale)
			fw.h.Frame(platform.FrameInfo{})
		}
		winWraps = append(winWraps, sw)
		return sw, nil
	}

	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		triggerEff := NewState(0)
		var wB *Window
		wA, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Mount(func(ic *InitContext) r1TriggerEffectComp {
			Effect(ic, func(cx *Cx) func() {
				if triggerEff.Get(cx) == 1 && wB != nil {
					wB.SetSize(Size{Width: 360, Height: 220})
				}
				return nil
			})
			return r1TriggerEffectComp{}
		}))
		if err != nil {
			return err
		}
		wB, err = a.OpenWindow(WindowOptions{Width: 240, Height: 140}, Div())
		if err != nil {
			return err
		}
		fwA, fwB := winWraps[0].fakeRealWindow, winWraps[1].fakeRealWindow
		surfA, surfB := gpuBE.surfaces[0], gpuBE.surfaces[1]

		// Initial top-level frames settle both windows.
		fwA.h.Frame(platform.FrameInfo{})
		fwB.h.Frame(platform.FrameInfo{})

		// 1. Window.Run calling wA.SetSize (triggers sync Resized + Frame while runDepth > 0).
		rendersBefore := surfA.renderCnt
		reqBefore := fwA.requestFrameCnt
		wA.Run(func(*Cx) {
			wA.SetSize(Size{Width: 320, Height: 200})
		})
		if surfA.renderCnt != rendersBefore {
			t.Fatalf("Window.Run sync Frame ran nested Render: %d -> %d", rendersBefore, surfA.renderCnt)
		}
		if fwA.requestFrameCnt <= reqBefore {
			t.Fatalf("Window.Run deferred Frame did not schedule RequestFrame: %d -> %d", reqBefore, fwA.requestFrameCnt)
		}
		fwA.h.Frame(platform.FrameInfo{})
		if surfA.renderCnt != rendersBefore+1 || wA.host.physWidth != 320 || wA.host.physHeight != 200 {
			t.Fatalf("top-level Frame after Window.Run did not present resized size: renders=%d phys=%dx%d",
				surfA.renderCnt, wA.host.physWidth, wA.host.physHeight)
		}

		// 2. Cross-window Effect calling wB.SetSize (triggers sync Resized + Frame during phaseDraining).
		rendersB := surfB.renderCnt
		reqB := fwB.requestFrameCnt
		triggerEff.Set(1)
		fwA.h.Frame(platform.FrameInfo{})
		plat.drainPosts()
		if surfB.renderCnt != rendersB {
			t.Fatalf("Effect cross-window sync Frame ran nested Render: %d -> %d", rendersB, surfB.renderCnt)
		}
		if fwB.requestFrameCnt <= reqB {
			t.Fatalf("Effect cross-window deferred Frame did not schedule RequestFrame: %d -> %d", reqB, fwB.requestFrameCnt)
		}
		fwB.h.Frame(platform.FrameInfo{})
		if surfB.renderCnt != rendersB+1 || wB.host.physWidth != 360 || wB.host.physHeight != 220 {
			t.Fatalf("top-level Frame on wB after Effect did not present: renders=%d phys=%dx%d",
				surfB.renderCnt, wB.host.physWidth, wB.host.physHeight)
		}

		// 3. Cross-window OnTimer calling wB.SetSize (triggers sync Resized + Frame while timers.draining).
		wA.pipeline.manualClock = true
		wA.pipeline.now = time.Unix(2000, 0)
		wA.Run(func(cx *Cx) {
			cx.After(5*time.Millisecond, func(*Cx) {
				wB.SetSize(Size{Width: 400, Height: 260})
			})
		})
		rendersB = surfB.renderCnt
		reqB = fwB.requestFrameCnt
		wA.pipeline.now = wA.pipeline.now.Add(10 * time.Millisecond)
		fwA.h.Frame(platform.FrameInfo{})
		if surfB.renderCnt != rendersB {
			t.Fatalf("OnTimer cross-window sync Frame ran nested Render: %d -> %d", rendersB, surfB.renderCnt)
		}
		if fwB.requestFrameCnt <= reqB {
			t.Fatalf("OnTimer cross-window deferred Frame did not schedule RequestFrame: %d -> %d", reqB, fwB.requestFrameCnt)
		}
		fwB.h.Frame(platform.FrameInfo{})
		if surfB.renderCnt != rendersB+1 || wB.host.physWidth != 400 || wB.host.physHeight != 260 {
			t.Fatalf("top-level Frame on wB after OnTimer did not present: renders=%d phys=%dx%d",
				surfB.renderCnt, wB.host.physWidth, wB.host.physHeight)
		}

		// 4. Synchronous reentrant Frame inside surfA.onRender (surfaceOpDepth > 0).
		rendersA := surfA.renderCnt
		reqA := fwA.requestFrameCnt
		reentered := false
		surfA.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
			if !reentered {
				reentered = true
				fwA.h.Frame(platform.FrameInfo{ContentLost: true})
			}
			return nil
		}
		fwA.h.Frame(platform.FrameInfo{ContentLost: true})
		surfA.onRender = nil
		if !reentered || surfA.renderCnt != rendersA+1 {
			t.Fatalf("onRender reentrant Frame failed: reentered=%v renders=%d->%d, want true/+1",
				reentered, rendersA, surfA.renderCnt)
		}
		if fwA.requestFrameCnt != reqA+1 {
			t.Fatalf("onRender deferred Frame did not schedule follow-up RequestFrame: %d -> %d", reqA, fwA.requestFrameCnt)
		}
		fwA.h.Frame(platform.FrameInfo{})
		if surfA.renderCnt != rendersA+2 {
			t.Fatalf("follow-up top-level Frame did not present: renders=%d, want %d", surfA.renderCnt, rendersA+2)
		}
		if syncSetSizeCalls != 3 {
			t.Fatalf("expected 3 sync SetSize callbacks (Run/Effect/Timer), got %d", syncSetSizeCalls)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

// TestR1HandleClosedOnActiveChangePanicReleasesSurfaceAndCore verifies P0-2:
// if OnActiveChange(false) panics during handleClosed, surface teardown and
// destroyCore MUST still execute before re-panicking so shutdownSync never
// tears down GPU Device with a live Surface.
func TestR1HandleClosedOnActiveChangePanicReleasesSurfaceAndCore(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}

	app := NewApp()
	var onClosedCnt int
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		w, err := a.OpenWindow(WindowOptions{
			Width:  200,
			Height: 120,
			OnActiveChange: func(_ *Cx, active bool) {
				if !active {
					panic("on-active-false-boom")
				}
			},
			OnClosed: func() { onClosedCnt++ },
		}, Div())
		if err != nil {
			return err
		}
		surf := gpuBE.surfaces[0]
		fw.h.FocusChanged(true)

		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			w.Close()
		}()
		if gotPanic != "on-active-false-boom" {
			t.Fatalf("recovered = %#v, want on-active-false-boom", gotPanic)
		}
		if !w.Closed() || w.host.state != realWinClosed || surf.closeCnt != 1 || len(a.Windows()) != 0 || onClosedCnt != 0 {
			t.Fatalf("post-panic close state mismatch: closed=%v state=%v surfClose=%d wins=%d onClosed=%d",
				w.Closed(), w.host.state, surf.closeCnt, len(a.Windows()), onClosedCnt)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
	if gpuBE.closeCnt != 1 {
		t.Fatalf("shutdownSync did not release GPU cleanly after OnActiveChange panic: gpuClose=%d", gpuBE.closeCnt)
	}
}

// TestR1OpenWindowBodyParentRevalidateStoppingAndPanicRollback verifies P1-4,
// G-A-R2 abortOpening primary/secondary panic merging, and P2-2
// (Window.Activate/Hide ignore stopping realAppHost).
func TestR1OpenWindowBodyParentRevalidateStoppingAndPanicRollback(t *testing.T) {
	t.Run("OpenGPUTriggersDeferredTerminateSkipsNewWindow", func(t *testing.T) {
		plat := newFakeRealPlatform()
		var newWinCalls int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			newWinCalls++
			return &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) {
			app.host.Load().requestDeferredTerminate()
			return &fakeGPUBackend{}, nil
		}, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if w != nil || !errors.Is(werr, errRealHostNotRunning) {
				t.Fatalf("OpenWindow after deferred terminate in openGPU = (%v, %v), want (nil, errRealHostNotRunning)", w, werr)
			}
			if newWinCalls != 0 {
				t.Fatalf("plat.NewWindow called %d times after deferred terminate in openGPU, want 0", newWinCalls)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("OpenGPUClosesParentRevalidatesBeforeNewWindow", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var newWinCalls int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			newWinCalls++
			return &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}, nil
		}
		app := NewApp()
		var parentWin *Window
		var closeParentInOpenGPU bool
		err := app.runWithPlatform(plat, func() (gpuBackend, error) {
			if closeParentInOpenGPU && parentWin != nil {
				closeParentInOpenGPU = false
				parentWin.Close()
			}
			return gpuBE, nil
		}, func(a *App) error {
			a.SetQuitOnLastWindowClosed(false)
			var werr error
			parentWin, werr = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			// Simulate GPU release while parent stays open so openGPU runs on child OpenWindow.
			a.host.Load().gpu = nil
			closeParentInOpenGPU = true
			beforeNewWin := newWinCalls
			child, cerr := a.OpenWindow(WindowOptions{Width: 160, Height: 100, Parent: parentWin}, Div())
			if child != nil || !errors.Is(cerr, errInvalidWindowParent) {
				t.Fatalf("OpenWindow with parent closed during openGPU = (%v, %v), want (nil, errInvalidWindowParent)", child, cerr)
			}
			if newWinCalls != beforeNewWin {
				t.Fatalf("plat.NewWindow called despite parent closing in openGPU: %d -> %d", beforeNewWin, newWinCalls)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("WindowSizeSyncClosedSkipsNewSurfaceAndClosesNativeWindow", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var sw *syncSetSizeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			sw = &syncSetSizeRealWindow{
				fakeRealWindow: fw,
				onSize: func() (float32, float32, float32) {
					fw.h.Closed()
					return opts.Width, opts.Height, 1
				},
			}
			return sw, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if w != nil || !errors.Is(werr, errWindowClosedDuringOpen) {
				t.Fatalf("OpenWindow with sync Closed in Size() = (%v, %v), want (nil, errWindowClosedDuringOpen)", w, werr)
			}
			if sw.closeCnt != 1 || len(gpuBE.surfaces) != 0 {
				t.Fatalf("pw.Size sync Closed leaked native window/surface: closeCnt=%d surfaces=%d, want 1/0",
					sw.closeCnt, len(gpuBE.surfaces))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("WindowTargetPanicRecoversNativeWindowAndGPUWithoutQuit", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var sw *syncSetSizeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			sw = &syncSetSizeRealWindow{
				fakeRealWindow: fw,
				onTarget: func() platform.SurfaceTarget {
					panic("pw-target-boom")
				},
			}
			return sw, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var gotPanic any
			func() {
				defer func() { gotPanic = recover() }()
				_, _ = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			}()
			if gotPanic != "pw-target-boom" {
				t.Fatalf("recovered = %#v, want pw-target-boom", gotPanic)
			}
			if sw.closeCnt != 1 || gpuBE.closeCnt != 1 || plat.quitCalls.Load() != 0 {
				t.Fatalf("pw.Target panic leaked resources: pwClose=%d gpuClose=%d quit=%d, want 1/1/0",
					sw.closeCnt, gpuBE.closeCnt, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("WindowTargetPrimaryAndCloseSecondaryPanicPreservesPrimary", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var gpuOpenCalls int
		var failFirst = true
		var closeCalls int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			if !failFirst {
				return fw, nil
			}
			failFirst = false
			return &syncSetSizeRealWindow{
				fakeRealWindow: fw,
				onTarget: func() platform.SurfaceTarget {
					panic("pw-target-primary")
				},
				onClose: func() {
					closeCalls++
					panic("pw-close-secondary")
				},
			}, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) {
			gpuOpenCalls++
			return gpuBE, nil
		}, func(a *App) error {
			var gotPanic any
			func() {
				defer func() { gotPanic = recover() }()
				_, _ = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			}()
			if gotPanic != "pw-target-primary" {
				t.Fatalf("recovered = %#v, want pw-target-primary", gotPanic)
			}
			if closeCalls != 1 || len(a.Windows()) != 0 || a.drainableWinCount != 0 || gpuBE.closeCnt != 1 || plat.quitCalls.Load() != 0 {
				t.Fatalf("primary+secondary abortOpening state mismatch: pwClose=%d wins=%d drainable=%d gpuClose=%d quit=%d, want 1/0/0/1/0",
					closeCalls, len(a.Windows()), a.drainableWinCount, gpuBE.closeCnt, plat.quitCalls.Load())
			}

			w2, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil || w2 == nil {
				t.Fatalf("subsequent OpenWindow after primary+secondary abortOpening = (%v, %v), want non-nil window", w2, werr)
			}
			if len(a.Windows()) != 1 || gpuOpenCalls != 2 {
				t.Fatalf("subsequent OpenWindow state: wins=%d gpuOpenCalls=%d, want 1/2", len(a.Windows()), gpuOpenCalls)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("P2_2_StoppingBlocksActivateHide", func(t *testing.T) {
		// P2-2: Activate/Hide on a stopping realAppHost perform 0 state mutation and 0 native calls.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fw1, fw2 *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			if fw1 == nil {
				fw1 = fw
			} else {
				fw2 = fw
			}
			return fw, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			wVis, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			wHid, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120, Hidden: true}, Div())
			if werr != nil {
				return werr
			}
			a.host.Load().requestDeferredTerminate()

			wVis.Hide()
			wHid.Activate()
			if !wVis.Visible() || wHid.Visible() || fw1.hideCnt != 0 || fw2.activateCnt != 0 {
				t.Fatalf("stopping host leaked Activate/Hide: vis=%v hid=%v hideCnt=%d actCnt=%d",
					wVis.Visible(), wHid.Visible(), fw1.hideCnt, fw2.activateCnt)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

type r2SysEnvRealPlatform struct {
	*fakeRealPlatform
	prefs            platform.SystemPreferencesSnapshot
	onPrefsChanged   func()
	locale           platform.LocaleSnapshot
	onLocaleChange   func()
	clipWatchCB      func()
	clipWatchCalls   int
	asyncClipWriteCB func(platform.ClipboardWriteResult)
}

var (
	_ platform.SystemPreferencesSource = (*r2SysEnvRealPlatform)(nil)
	_ platform.LocaleSource            = (*r2SysEnvRealPlatform)(nil)
	_ platform.LocaleWatcher           = (*r2SysEnvRealPlatform)(nil)
	_ platform.ClipboardWatcher        = (*r2SysEnvRealPlatform)(nil)
	_ platform.AsyncClipboard          = (*r2SysEnvRealPlatform)(nil)
)

func (p *r2SysEnvRealPlatform) SystemPreferences() platform.SystemPreferencesSnapshot { return p.prefs }
func (p *r2SysEnvRealPlatform) WatchSystemPreferences(changed func())                 { p.onPrefsChanged = changed }
func (p *r2SysEnvRealPlatform) SystemLocale() platform.LocaleSnapshot                 { return p.locale.Clone() }
func (p *r2SysEnvRealPlatform) WatchLocale(changed func())                            { p.onLocaleChange = changed }
func (p *r2SysEnvRealPlatform) WatchClipboard(changed func()) {
	p.clipWatchCB = changed
	p.clipWatchCalls++
}
func (p *r2SysEnvRealPlatform) SetClipboardWriteHandler(fn func(platform.ClipboardWriteResult)) {
	p.asyncClipWriteCB = fn
}

type r3ClosePanicWindow struct {
	*fakeRealWindow
	onClosePanic func()
}

func (w *r3ClosePanicWindow) Close() {
	if w.onClosePanic != nil {
		w.onClosePanic()
	}
	w.fakeRealWindow.Close()
}

type r3SyncQuitPlatform struct {
	*fakeRealPlatform
	onQuit func()
}

func (p *r3SyncQuitPlatform) Quit() {
	p.fakeRealPlatform.Quit()
	if p.onQuit != nil {
		p.onQuit()
	}
}

type r2SizeLimitsRealWindow struct {
	*syncSetSizeRealWindow
	setLimitsCalls int
}

var _ platform.SizeLimitsWindow = (*r2SizeLimitsRealWindow)(nil)

func (w *r2SizeLimitsRealWindow) SetSizeLimits(minW, minH, maxW, maxH float32) {
	w.setLimitsCalls++
}

// TestR2AppLevelReentrantFrameGuardG_P0_1 verifies G-P0-1 across all 4 App-level
// reentrant Frame scenarios: sibling Render, OnClick SetSize, App.Batch, and
// drainExternalPosts.
func TestR2AppLevelReentrantFrameGuardG_P0_1(t *testing.T) {
	t.Run("SiblingWindowFrameDefersDuringWinASurfaceRender", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fws []*fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			fws = append(fws, fw)
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			if _, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div()); werr != nil {
				return werr
			}
			if _, werr := a.OpenWindow(WindowOptions{Width: 220, Height: 140}, Div()); werr != nil {
				return werr
			}
			fwA, fwB := fws[0], fws[1]
			surfA, surfB := gpuBE.surfaces[0], gpuBE.surfaces[1]
			fwA.h.Frame(platform.FrameInfo{})
			fwB.h.Frame(platform.FrameInfo{})

			rendersB := surfB.renderCnt
			reqB := fwB.requestFrameCnt
			fired := false
			surfA.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
				if !fired {
					fired = true
					fwB.h.Frame(platform.FrameInfo{ContentLost: true})
				}
				return nil
			}
			fwA.h.Frame(platform.FrameInfo{ContentLost: true})
			surfA.onRender = nil
			if !fired || surfB.renderCnt != rendersB {
				t.Fatalf("sibling fwB.Frame reentered Render during winA Render: fired=%v rendersB=%d->%d",
					fired, rendersB, surfB.renderCnt)
			}
			if fwB.requestFrameCnt != reqB+1 {
				t.Fatalf("deferred sibling fwB.Frame did not schedule RequestFrame: %d -> %d", reqB, fwB.requestFrameCnt)
			}
			fwB.h.Frame(platform.FrameInfo{})
			if surfB.renderCnt != rendersB+1 {
				t.Fatalf("top-level fwB.Frame after defer did not present: rendersB=%d, want %d", surfB.renderCnt, rendersB+1)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("OnClickSetSizeSyncFrameDefersAndActionStillRuns", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var sw *syncSetSizeRealWindow
		var syncSetSizeCalls int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			sw = &syncSetSizeRealWindow{fakeRealWindow: fw}
			sw.onSetSize = func(width, height float32) {
				syncSetSizeCalls++
				fw.h.Resized(width, height, fw.scale)
				fw.h.Frame(platform.FrameInfo{})
			}
			return sw, nil
		}

		act := NewAction("r2.p0_1.onclick.setsize", Interact)
		var clicks, actions int
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var w *Window
			var werr error
			w, werr = a.OpenWindow(WindowOptions{Width: 200, Height: 120},
				Div().
					Style(NewStyle().Width(200).Height(120).Build()).
					OnClick(func(*Cx) {
						clicks++
						w.SetSize(Size{Width: 340, Height: 220})
					}).
					Action(act).
					On(act.Handle(func(*Cx) error {
						actions++
						return nil
					})),
			)
			if werr != nil {
				return werr
			}
			fw := sw.fakeRealWindow
			surf := gpuBE.surfaces[0]
			fw.h.Frame(platform.FrameInfo{})
			fw.h.FocusChanged(true)

			rendersBefore := surf.renderCnt
			fw.h.Pointer(platform.PointerEvent{
				Phase: platform.PointerDown, Type: platform.PointerMouse, Primary: true,
				Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, X: 40, Y: 40,
			})
			fw.h.Pointer(platform.PointerEvent{
				Phase: platform.PointerUp, Type: platform.PointerMouse, Primary: true,
				Button: platform.PointerButtonPrimary, X: 40, Y: 40,
			})
			if syncSetSizeCalls != 1 || clicks != 1 || actions != 1 {
				t.Fatalf("OnClick SetSize broke Action dispatch: syncSetSize=%d clicks=%d actions=%d, want 1/1/1",
					syncSetSizeCalls, clicks, actions)
			}
			if surf.renderCnt != rendersBefore {
				t.Fatalf("sync Frame inside OnClick SetSize ran nested Render: %d -> %d", rendersBefore, surf.renderCnt)
			}
			fw.h.Frame(platform.FrameInfo{})
			if surf.renderCnt != rendersBefore+1 || w.host.physWidth != 340 || w.host.physHeight != 220 {
				t.Fatalf("follow-up top-level Frame did not present new size: renders=%d phys=%dx%d",
					surf.renderCnt, w.host.physWidth, w.host.physHeight)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("AppBatchSyncFrameDefersWithoutTornPresent", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}

		sA := NewState(0)
		sB := NewState(0)
		var observedPairs [][2]int
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			if _, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(cx *Cx) Element {
				observedPairs = append(observedPairs, [2]int{sA.Get(cx), sB.Get(cx)})
				return Div()
			})); werr != nil {
				return werr
			}
			surf := gpuBE.surfaces[0]
			fw.h.Frame(platform.FrameInfo{})
			rendersBefore := surf.renderCnt
			reqBefore := fw.requestFrameCnt
			pairsBeforeBatch := len(observedPairs)

			a.Batch(func() {
				sA.Set(1)
				// Mid-batch synchronous Frame must defer so torn (1, 0) is never built/rendered.
				fw.h.Frame(platform.FrameInfo{ContentLost: true})
				sB.Set(1)
			})
			if surf.renderCnt != rendersBefore || len(observedPairs) != pairsBeforeBatch {
				t.Fatalf("sync Frame during App.Batch rendered or built torn state: renders=%d->%d pairs=%v",
					rendersBefore, surf.renderCnt, observedPairs)
			}
			if fw.requestFrameCnt <= reqBefore {
				t.Fatalf("deferred Frame during App.Batch did not wake: req=%d->%d", reqBefore, fw.requestFrameCnt)
			}
			fw.h.Frame(platform.FrameInfo{})
			if surf.renderCnt != rendersBefore+1 || len(observedPairs) <= pairsBeforeBatch {
				t.Fatalf("post-Batch Frame did not present: renders=%d->%d pairs=%v",
					rendersBefore, surf.renderCnt, observedPairs)
			}
			for _, pair := range observedPairs {
				if pair != [2]int{0, 0} && pair != [2]int{1, 1} {
					t.Fatalf("observed torn intermediate state %v in %v", pair, observedPairs)
				}
			}
			if observedPairs[len(observedPairs)-1] != [2]int{1, 1} {
				t.Fatalf("final observed pair = %v, want [1 1] (all=%v)", observedPairs[len(observedPairs)-1], observedPairs)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("DrainExternalPostsReentrantFramePreservesNeedsDeferredWake", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}

		sig := NewState(0)
		var builtVals []int
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(cx *Cx) Element {
				builtVals = append(builtVals, sig.Get(cx))
				return Div()
			}))
			if werr != nil {
				return werr
			}
			surf := gpuBE.surfaces[0]
			fw.h.Frame(platform.FrameInfo{})

			// Case A: top-level drainUIPump -> drainExternalPosts -> sync Frame defers & requests frame.
			rendersBefore := surf.renderCnt
			reqBefore := fw.requestFrameCnt
			a.Post(func() {
				sig.Set(1)
				fw.h.Frame(platform.FrameInfo{ContentLost: true})
			})
			plat.drainPosts()
			if surf.renderCnt != rendersBefore {
				t.Fatalf("sync Frame inside drainUIPump ran nested Render: %d -> %d", rendersBefore, surf.renderCnt)
			}
			if fw.requestFrameCnt <= reqBefore {
				t.Fatalf("deferred Frame inside drainUIPump did not RequestFrame: %d -> %d", reqBefore, fw.requestFrameCnt)
			}
			fw.h.Frame(platform.FrameInfo{})
			if surf.renderCnt != rendersBefore+1 || builtVals[len(builtVals)-1] != 1 {
				t.Fatalf("top-level Frame after drainUIPump defer mismatch: renders=%d vals=%v", surf.renderCnt, builtVals)
			}

			// Case B: Frame -> drainAppWork -> drainExternalPosts -> sync Frame preserves needsDeferredWake.
			rendersBefore = surf.renderCnt
			var sawDeferredWakeAfterReentrant bool
			a.Post(func() {
				sig.Set(2)
				fw.h.Frame(platform.FrameInfo{ContentLost: true})
				sawDeferredWakeAfterReentrant = w.host.needsDeferredWake
			})
			// Deliver the pending external post inside fw.h.Frame's drainAppWork (do not call drainPosts first).
			fw.h.Frame(platform.FrameInfo{})
			if !sawDeferredWakeAfterReentrant {
				t.Fatal("reentrant Frame inside drainAppWork->drainExternalPosts erased needsDeferredWake")
			}
			if surf.renderCnt != rendersBefore+1 || builtVals[len(builtVals)-1] != 2 {
				t.Fatalf("outer Frame after reentrant drainExternalPosts mismatch: renders=%d->%d vals=%v",
					rendersBefore, surf.renderCnt, builtVals)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	// G-R3 Group 2: hostCallbackDepth > 0 (OnCloseRequest, OnSystemPreferencesChange,
	// OnClipboardChange, sibling OnClosed) must defer synchronous Frame without nested
	// Render or torn [1 0] build, then present full [1 1] on the follow-up top-level Frame.
	for _, cbKind := range []string{"OnCloseRequest", "OnSystemPreferencesChange", "OnClipboardChange", "SiblingOnClosed"} {
		t.Run("HostCallbackScopeDefersSyncFrame/"+cbKind, func(t *testing.T) {
			base := newFakeRealPlatform()
			plat := &r2SysEnvRealPlatform{
				fakeRealPlatform: base,
				prefs:            platform.SystemPreferencesSnapshot{Dark: false, TextScale: 1},
				locale:           platform.LocaleSnapshot{Languages: []string{"en-US"}},
			}
			gpuBE := &fakeGPUBackend{}
			var fws []*fakeRealWindow
			base.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw := &fakeRealWindow{plat: base, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
				fws = append(fws, fw)
				return fw, nil
			}

			sA := NewState(0)
			sB := NewState(0)
			var pairs [][2]int
			var cbRan bool
			var rendersDuringCB int
			app := NewApp()
			err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
				var targetFW *fakeRealWindow
				var targetSurf *fakeRenderSurface
				runMutateAndSyncFrame := func() {
					cbRan = true
					before := targetSurf.renderCnt
					sA.Set(1)
					targetFW.h.Frame(platform.FrameInfo{ContentLost: true})
					rendersDuringCB = targetSurf.renderCnt - before
					sB.Set(1)
				}

				optsA := WindowOptions{Width: 200, Height: 120}
				if cbKind == "OnCloseRequest" {
					optsA.OnCloseRequest = func(*Cx) bool {
						runMutateAndSyncFrame()
						return false
					}
				}
				if _, werr := a.OpenWindow(optsA, Func(func(cx *Cx) Element {
					pairs = append(pairs, [2]int{sA.Get(cx), sB.Get(cx)})
					return Div()
				})); werr != nil {
					return werr
				}
				targetFW = fws[0]
				targetSurf = gpuBE.surfaces[0]
				targetFW.h.Frame(platform.FrameInfo{})

				switch cbKind {
				case "OnCloseRequest":
					if targetFW.h.CloseRequested() {
						t.Fatal("OnCloseRequest returned true, want false")
					}
				case "OnSystemPreferencesChange":
					a.OnSystemPreferencesChange(func(SystemPreferences) { runMutateAndSyncFrame() })
					plat.prefs.Dark = true
					plat.onPrefsChanged()
					base.drainPosts()
				case "OnClipboardChange":
					a.OnClipboardChange(func(DataFormat) { runMutateAndSyncFrame() })
					plat.clipWatchCB()
				case "SiblingOnClosed":
					wB, werr := a.OpenWindow(WindowOptions{
						Width:    180,
						Height:   100,
						OnClosed: func() { runMutateAndSyncFrame() },
					}, Div())
					if werr != nil {
						return werr
					}
					wB.Close()
				}

				if !cbRan || rendersDuringCB != 0 {
					t.Fatalf("%s nested Frame leaked render: cbRan=%v rendersDuringCB=%d", cbKind, cbRan, rendersDuringCB)
				}
				for _, pair := range pairs {
					if pair == ([2]int{1, 0}) {
						t.Fatalf("%s observed torn [1 0] state: %v", cbKind, pairs)
					}
				}
				rendersBefore := targetSurf.renderCnt
				targetFW.h.Frame(platform.FrameInfo{})
				if targetSurf.renderCnt != rendersBefore+1 || pairs[len(pairs)-1] != ([2]int{1, 1}) {
					t.Fatalf("%s follow-up Frame mismatch: renders=%d->%d pairs=%v",
						cbKind, rendersBefore, targetSurf.renderCnt, pairs)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatform(%s): %v", cbKind, err)
			}
		})
	}
}

// TestR3DrainUIPumpPassBoundSettleBeforeYieldG_P0_1 verifies G-R3 Group 3 #1:
// when the maxPumpDrainPasses-th post closes the last window AND re-posts:
//  1. A panic in gpuBE.onClose during flushDeferredZeroWindowSettle propagates
//     cleanly with h.pumpInFlight == 0 and no deadlock in awaitPumpQuiescent.
//  2. A synchronous Quit -> onPlatformShutdownHook inside flushDeferredZeroWindowSettle
//     completes without deadlocking and emits zero redundant follow-up wakeups.
func TestR3DrainUIPumpPassBoundSettleBeforeYieldG_P0_1(t *testing.T) {
	t.Run("Pass8LastWindowCloseGPUClosePanicLeavesPumpInFlightZeroNoDeadlock", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		gpuBE.onClose = func() { panic("pass8-gpu-close-boom") }

		var runs int
		plat.runLoopDriver = func(p *fakeRealPlatform, ready func()) error {
			if ready != nil {
				ready()
			}
			p.drainPosts()
			return nil
		}

		var gotHost *realAppHost
		done := make(chan any, 1)
		go func() {
			app := NewApp()
			var p any
			func() {
				defer func() { p = recover() }()
				_ = app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
					gotHost = a.host.Load()
					w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if werr != nil {
						return werr
					}
					var self func()
					self = func() {
						runs++
						if runs == maxPumpDrainPasses {
							w.Close()
							a.Post(func() {})
							return
						}
						a.Post(self)
					}
					a.Post(self)
					return nil
				})
			}()
			done <- p
		}()

		select {
		case p := <-done:
			if p != "pass8-gpu-close-boom" {
				t.Fatalf("recovered panic = %#v, want pass8-gpu-close-boom", p)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("drainUIPump pass8 GPU close panic deadlocked awaitPumpQuiescent")
		}
		if runs != maxPumpDrainPasses {
			t.Fatalf("runs = %d, want %d", runs, maxPumpDrainPasses)
		}
		gotHost.pumpMu.Lock()
		inFlight := gotHost.pumpInFlight
		gotHost.pumpMu.Unlock()
		if inFlight != 0 {
			t.Fatalf("h.pumpInFlight = %d after pass8 panic, want 0", inFlight)
		}
	})

	t.Run("Pass8LastWindowCloseSyncShutdownHookNoDeadlockZeroRedundantWake", func(t *testing.T) {
		base := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var hookInvoked bool
		var runs int
		var postBeforeQuit int

		plat := &r3SyncQuitPlatform{
			fakeRealPlatform: base,
			onQuit: func() {
				if !hookInvoked {
					hookInvoked = true
					base.mu.Lock()
					postBeforeQuit = base.postCalls
					base.mu.Unlock()
					base.invokeShutdownHook()
				}
			},
		}
		base.runLoopDriver = func(p *fakeRealPlatform, ready func()) error {
			if ready != nil {
				ready()
			}
			for {
				p.mu.Lock()
				if len(p.posts) == 0 {
					p.mu.Unlock()
					break
				}
				fn := p.posts[0]
				p.posts = p.posts[1:]
				p.mu.Unlock()
				fn()
			}
			return nil
		}

		done := make(chan error, 1)
		go func() {
			app := NewApp()
			done <- app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
				w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
				if werr != nil {
					return werr
				}
				var self func()
				self = func() {
					runs++
					if runs == maxPumpDrainPasses {
						w.Close()
						a.Post(func() {})
						return
					}
					a.Post(self)
				}
				a.Post(self)
				return nil
			})
		}()

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("runWithPlatform: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("pass8 sync Quit->onPlatformShutdownHook deadlocked")
		}
		base.mu.Lock()
		extraPosts := base.postCalls - postBeforeQuit
		base.mu.Unlock()
		if !hookInvoked || runs != maxPumpDrainPasses || extraPosts != 0 {
			t.Fatalf("pass8 sync shutdown mismatch: hook=%v runs=%d extraPosts=%d",
				hookInvoked, runs, extraPosts)
		}
	})
}

// TestR2PumpDrainPassBoundYieldsToNativeLoopG_P1_1 verifies G-P1-1:
// a self-posting Post callback executes at most maxPumpDrainPasses per native
// Post turn before yielding back to the native event loop, and Quit() mid-stream
// terminates cleanly.
func TestR2PumpDrainPassBoundYieldsToNativeLoopG_P1_1(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}

	var runs int
	var perTurnCounts []int
	plat.runLoopDriver = func(p *fakeRealPlatform, ready func()) error {
		if ready != nil {
			ready()
		}
		for range 10 {
			p.mu.Lock()
			if len(p.posts) == 0 {
				p.mu.Unlock()
				break
			}
			fn := p.posts[0]
			p.posts = p.posts[1:]
			p.mu.Unlock()

			before := runs
			fn()
			perTurnCounts = append(perTurnCounts, runs-before)
			if p.quitCalls.Load() > 0 {
				break
			}
		}
		return nil
	}

	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		var self func()
		self = func() {
			runs++
			if runs == maxPumpDrainPasses+4 {
				a.Quit()
				return
			}
			a.Post(self)
		}
		if !a.Post(self) {
			t.Fatal("initial self-post rejected")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
	if len(perTurnCounts) != 2 {
		t.Fatalf("native Post turns = %v (runs=%d), want 2 turns [%d, 4]", perTurnCounts, runs, maxPumpDrainPasses)
	}
	if perTurnCounts[0] != maxPumpDrainPasses || perTurnCounts[1] != 4 {
		t.Fatalf("per-turn runs = %v, want [%d, 4]", perTurnCounts, maxPumpDrainPasses)
	}
	if plat.quitCalls.Load() < 1 {
		t.Fatal("Quit() during self-posting pump stream did not take effect")
	}
}

// TestR2SystemEnvOutboxCallbackScopeG_P1_2 verifies G-P1-2:
// OnSystemPreferencesChange and OnSystemLocaleChange run inside runHostCallbackScope,
// protecting close-last-window-then-OpenWindow from premature GPU/Quit teardown and
// deferring reentrant Terminate() to the top-level safepoint.
func TestR2SystemEnvOutboxCallbackScopeG_P1_2(t *testing.T) {
	for _, kind := range []string{"prefs", "locale"} {
		t.Run(kind+"/CloseLastThenOpenWindowKeepsGPUAlive", func(t *testing.T) {
			base := newFakeRealPlatform()
			plat := &r2SysEnvRealPlatform{
				fakeRealPlatform: base,
				prefs:            platform.SystemPreferencesSnapshot{Dark: false, TextScale: 1},
				locale:           platform.LocaleSnapshot{Languages: []string{"en-US"}},
			}
			gpuBE := &fakeGPUBackend{}

			app := NewApp()
			var cbRan bool
			var gpuClosedInside int
			var quitInside int32
			var w2 *Window
			err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
				w1, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
				if werr != nil {
					return werr
				}
				onChange := func() {
					cbRan = true
					w1.Close()
					gpuClosedInside = gpuBE.closeCnt
					quitInside = plat.quitCalls.Load()
					var err2 error
					w2, err2 = a.OpenWindow(WindowOptions{Width: 220, Height: 140}, Div())
					if err2 != nil {
						t.Errorf("OpenWindow inside %s callback failed: %v", kind, err2)
					}
				}
				if kind == "prefs" {
					a.OnSystemPreferencesChange(func(SystemPreferences) { onChange() })
					plat.prefs.Dark = true
					plat.onPrefsChanged()
				} else {
					a.OnSystemLocaleChange(func(Locale) { onChange() })
					plat.locale.Languages = []string{"ja-JP"}
					plat.onLocaleChange()
				}
				plat.drainPosts()
				if !cbRan || gpuClosedInside != 0 || quitInside != 0 || gpuBE.closeCnt != 0 || plat.quitCalls.Load() != 0 {
					t.Fatalf("%s close+reopen leaked teardown: cb=%v gpuIn=%d quitIn=%d gpuAfter=%d quitAfter=%d",
						kind, cbRan, gpuClosedInside, quitInside, gpuBE.closeCnt, plat.quitCalls.Load())
				}
				if w2 == nil || w2.Closed() || len(a.Windows()) != 1 {
					t.Fatalf("%s replacement window invalid: w2=%v wins=%d", kind, w2, len(a.Windows()))
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatform: %v", err)
			}
		})

		t.Run(kind+"/ReentrantTerminateDefersToSafepoint", func(t *testing.T) {
			base := newFakeRealPlatform()
			plat := &r2SysEnvRealPlatform{
				fakeRealPlatform: base,
				prefs:            platform.SystemPreferencesSnapshot{Dark: false, TextScale: 1},
				locale:           platform.LocaleSnapshot{Languages: []string{"en-US"}},
			}
			gpuBE := &fakeGPUBackend{}

			app := NewApp()
			var cbRan bool
			var phaseInside hostStopPhase
			var winClosedInside bool
			var gpuClosedInside int
			err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
				w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
				if werr != nil {
					return werr
				}
				onChange := func() {
					cbRan = true
					plat.getAppHandler().Terminate()
					phaseInside = a.host.Load().stopPhaseValue()
					winClosedInside = w.Closed()
					gpuClosedInside = gpuBE.closeCnt
				}
				if kind == "prefs" {
					a.OnSystemPreferencesChange(func(SystemPreferences) { onChange() })
					plat.prefs.Dark = true
					plat.onPrefsChanged()
				} else {
					a.OnSystemLocaleChange(func(Locale) { onChange() })
					plat.locale.Languages = []string{"fr-FR"}
					plat.onLocaleChange()
				}
				plat.drainPosts()
				if !cbRan || phaseInside != hostTerminateDeferred || winClosedInside || gpuClosedInside != 0 {
					t.Fatalf("%s Terminate did not defer: cb=%v phase=%v winClosed=%v gpuClosed=%d",
						kind, cbRan, phaseInside, winClosedInside, gpuClosedInside)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatform: %v", err)
			}
			if gpuBE.closeCnt != 1 || len(app.Windows()) != 0 {
				t.Fatalf("%s shutdownHook did not complete deferred shutdown: gpuClose=%d wins=%d",
					kind, gpuBE.closeCnt, len(app.Windows()))
			}
		})
	}
}

// TestR2ShutdownSyncMultiWindowPanicAndSurfacePanicG_P1_3 verifies G-P1-3 and
// core-side G-P1-4 lifecycle guards (closing meta writes & stopping clipboard watch).
func TestR2ShutdownSyncMultiWindowPanicAndSurfacePanicG_P1_3(t *testing.T) {
	t.Run("ShutdownSyncIsolatesFirstWindowPanicAndCompletesTeardownAndAwaitPump", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fws []*fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			fws = append(fws, fw)
			return fw, nil
		}

		app := NewApp()
		var w1Closed, w2Closed bool
		var w1OnClosed int
		var w1, w2 *Window
		var gotPanic any
		pumpDone := make(chan struct{})
		releasePump := make(chan struct{})
		var awaitedPumpBeforeRethrow bool

		func() {
			defer func() { gotPanic = recover() }()
			_ = app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
				var err error
				w1, err = a.OpenWindow(WindowOptions{
					Width:    200,
					Height:   120,
					OnClosed: func() { w1OnClosed++ },
				}, Div())
				if err != nil {
					return err
				}
				w2, err = a.OpenWindow(WindowOptions{
					Width:  220,
					Height: 140,
					OnActiveChange: func(_ *Cx, active bool) {
						if !active {
							panic("w2-shutdown-active-boom")
						}
					},
				}, Div())
				if err != nil {
					return err
				}
				// Focus w2 so shutdownSync (closing in reverse order: w2 then w1) panics on w2.
				fws[1].h.FocusChanged(true)

				// Simulate an in-flight off-thread plat.Post that finishes slightly after shutdown starts;
				// onPlatformShutdownHook's defer awaitPumpQuiescent must wait for it even while panicking.
				h := a.host.Load()
				h.pumpMu.Lock()
				h.pumpInFlight++
				h.pumpMu.Unlock()
				go func() {
					<-releasePump
					time.Sleep(10 * time.Millisecond)
					h.pumpMu.Lock()
					h.pumpInFlight--
					close(pumpDone)
					if h.pumpInFlight == 0 && !h.pumpOpen && h.pumpCond != nil {
						h.pumpCond.Broadcast()
					}
					h.pumpMu.Unlock()
				}()
				close(releasePump)
				return nil
			})
		}()

		select {
		case <-pumpDone:
			awaitedPumpBeforeRethrow = true
		default:
		}
		w1Closed = w1 != nil && w1.Closed()
		w2Closed = w2 != nil && w2.Closed()

		if gotPanic != "w2-shutdown-active-boom" {
			t.Fatalf("recovered panic = %#v, want w2-shutdown-active-boom", gotPanic)
		}
		if !awaitedPumpBeforeRethrow {
			t.Fatal("shutdown panic unwound before awaitPumpQuiescent finished")
		}
		if !w1Closed || !w2Closed || w1OnClosed != 1 {
			t.Fatalf("windows teardown incomplete: w1Closed=%v w2Closed=%v w1OnClosed=%d", w1Closed, w2Closed, w1OnClosed)
		}
		if gpuBE.closeCnt != 1 || len(app.Windows()) != 0 {
			t.Fatalf("GPU/window cleanup incomplete: gpuClose=%d wins=%d", gpuBE.closeCnt, len(app.Windows()))
		}
		if app.fonts.sys != nil {
			t.Fatal("App.fonts not released on shutdownSync panic")
		}
		select {
		case <-app.closedCh:
		default:
			t.Fatal("App.closedCh not closed after shutdownSync panic")
		}
	})

	t.Run("HandleClosedSurfaceClosePanicStillDestroysCoreAndClosesState", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}

		app := NewApp()
		var onClosedCnt int
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{
				Width:    200,
				Height:   120,
				OnClosed: func() { onClosedCnt++ },
			}, Div())
			if werr != nil {
				return werr
			}
			gpuBE.surfaces[0].onClose = func() { panic("surface-close-boom") }

			var gotPanic any
			func() {
				defer func() { gotPanic = recover() }()
				w.Close()
			}()
			if gotPanic != "surface-close-boom" {
				t.Fatalf("recovered = %#v, want surface-close-boom", gotPanic)
			}
			if !w.Closed() || w.host.state != realWinClosed || len(a.Windows()) != 0 || onClosedCnt != 0 {
				t.Fatalf("post-surface-panic state mismatch: closed=%v state=%v wins=%d onClosed=%d",
					w.Closed(), w.host.state, len(a.Windows()), onClosedCnt)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if gpuBE.closeCnt != 1 {
			t.Fatalf("GPU not released cleanly after surface close panic: closeCnt=%d", gpuBE.closeCnt)
		}
	})

	t.Run("G_P1_4_ClosingMetaWriteNoOpAndStoppingClipboardWatchBlocked", func(t *testing.T) {
		base := newFakeRealPlatform()
		plat := &r2SysEnvRealPlatform{fakeRealPlatform: base}
		gpuBE := &fakeGPUBackend{}
		var limWin *r2SizeLimitsRealWindow
		var setSizeCalls int
		base.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{plat: base, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			sw := &syncSetSizeRealWindow{
				fakeRealWindow: fw,
				onSetSize:      func(float32, float32) { setSizeCalls++ },
			}
			limWin = &r2SizeLimitsRealWindow{syncSetSizeRealWindow: sw}
			return limWin, nil
		}

		app := NewApp()
		var clipEvents int
		var closingMetaRan bool
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var w *Window
			var werr error
			w, werr = a.OpenWindow(WindowOptions{
				Title:  "initial",
				Width:  200,
				Height: 120,
				OnActiveChange: func(_ *Cx, active bool) {
					if !active && w.host.state == realWinClosing {
						closingMetaRan = true
						w.SetTitle("must-not-write")
						w.SetSize(Size{Width: 400, Height: 300})
						w.SetSizeLimits(Size{Width: 100, Height: 100}, Size{Width: 500, Height: 500})
					}
				},
			}, Div())
			if werr != nil {
				return werr
			}
			limWin.h.FocusChanged(true)
			w.Close()
			if !closingMetaRan {
				t.Fatal("OnActiveChange(false) during realWinClosing did not run")
			}
			if limWin.title != "" || setSizeCalls != 0 || limWin.setLimitsCalls != 0 {
				t.Fatalf("meta writes leaked during realWinClosing: title=%q setSize=%d setLimits=%d",
					limWin.title, setSizeCalls, limWin.setLimitsCalls)
			}

			// Re-open window and verify all 4 platform inbound callbacks (WatchClipboard,
			// WatchSystemPreferences, WatchLocale, AsyncClipboard write result) are blocked
			// across hostTerminateDeferred and fatalShown states.
			if _, werr = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div()); werr != nil {
				return werr
			}
			var prefEvents, localeEvents, errEvents int
			a.OnError(func(error) { errEvents++ })
			a.OnClipboardChange(func(DataFormat) { clipEvents++ })
			a.OnSystemPreferencesChange(func(SystemPreferences) { prefEvents++ })
			a.OnSystemLocaleChange(func(Locale) { localeEvents++ })
			if plat.clipWatchCB == nil || plat.onPrefsChanged == nil || plat.onLocaleChange == nil || plat.asyncClipWriteCB == nil {
				t.Fatalf("platform watchers not registered: clip=%v prefs=%v locale=%v asyncClip=%v",
					plat.clipWatchCB != nil, plat.onPrefsChanged != nil, plat.onLocaleChange != nil, plat.asyncClipWriteCB != nil)
			}

			fireAllInbound := func() {
				plat.prefs.Dark = !plat.prefs.Dark
				if len(plat.locale.Languages) > 0 && plat.locale.Languages[0] == "ja-JP" {
					plat.locale.Languages = []string{"fr-FR"}
				} else {
					plat.locale.Languages = []string{"ja-JP"}
				}
				plat.clipWatchCB()
				plat.onPrefsChanged()
				plat.onLocaleChange()
				plat.asyncClipWriteCB(platform.ClipboardWriteResult{})
				plat.asyncClipWriteCB(platform.ClipboardWriteResult{Err: errors.New("async-clip-err")})
				base.drainPosts()
			}

			// 1. hostTerminateDeferred
			h := a.host.Load()
			h.requestDeferredTerminate()
			fireAllInbound()

			// 2. fatalShown
			h.setStopPhase(hostRunning)
			h.fatalShown.Store(true)
			fireAllInbound()

			if clipEvents != 0 || prefEvents != 0 || localeEvents != 0 || errEvents != 0 {
				t.Fatalf("stopping/fatal inbound callbacks leaked: clip=%d prefs=%d locale=%d errs=%d",
					clipEvents, prefEvents, localeEvents, errEvents)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("NativeWindowClosePanicBeforeClosedStillReleasesSurfaceBeforeGPU", func(t *testing.T) {
		var order []string
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{order: &order}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1, order: &order}
			return &r3ClosePanicWindow{
				fakeRealWindow: fw,
				onClosePanic: func() {
					order = append(order, "PlatWindow.Close.Panic")
					panic("native-close-before-closed-boom")
				},
			}, nil
		}

		app := NewApp()
		var w *Window
		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			_ = app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
				var werr error
				w, werr = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
				if werr != nil {
					return werr
				}
				return nil
			})
		}()

		if gotPanic != "native-close-before-closed-boom" {
			t.Fatalf("recovered panic = %#v, want native-close-before-closed-boom", gotPanic)
		}
		if w == nil || !w.Closed() || w.host.state != realWinClosed || len(app.Windows()) != 0 {
			t.Fatalf("post-panic window state incomplete: closed=%v state=%v wins=%d",
				w != nil && w.Closed(), w.host.state, len(app.Windows()))
		}
		surfIdx := slices.Index(order, "Surface.Close")
		gpuIdx := slices.Index(order, "GPU.Close")
		if surfIdx < 0 || gpuIdx < 0 || surfIdx > gpuIdx {
			t.Fatalf("Surface must close strictly before GPU Device: order=%v", order)
		}
	})

	t.Run("OnPlatformShutdownHookDirectDeferAwaitsPumpOnPanic", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		gpuBE.onClose = func() { panic("direct-hook-gpu-boom") }

		app := NewApp()
		h := &realAppHost{app: app, openGPU: func() (gpuBackend, error) { return gpuBE, nil }, gpu: gpuBE, pumpOpen: true, pumpInFlight: 1}
		h.pumpCond = sync.NewCond(&h.pumpMu)
		app.host.Store(h)

		pumpDone := make(chan struct{})
		go func() {
			time.Sleep(15 * time.Millisecond)
			h.pumpMu.Lock()
			h.pumpInFlight--
			close(pumpDone)
			if h.pumpInFlight == 0 && !h.pumpOpen && h.pumpCond != nil {
				h.pumpCond.Broadcast()
			}
			h.pumpMu.Unlock()
		}()

		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			h.onPlatformShutdownHook()
		}()

		select {
		case <-pumpDone:
		default:
			t.Fatal("onPlatformShutdownHook panicked out before its own defer awaitPumpQuiescent completed")
		}
		if gotPanic != "direct-hook-gpu-boom" {
			t.Fatalf("recovered = %#v, want direct-hook-gpu-boom", gotPanic)
		}
		_ = plat
	})
}

type fakeGeometryRealWindow struct {
	*fakeRealWindow

	state           platform.WindowState
	normalW         float32
	normalH         float32
	placement       string
	stateCalls      int
	normalSizeCalls int
	placementCalls  int

	setSizeCalls       []Size
	setMaximizedCalls  []bool
	setFullScreenCalls []bool
	minimizeCalls      int
	toggleMaxCalls     int

	onState         func(*fakeGeometryRealWindow) platform.WindowState
	onNormalSize    func(*fakeGeometryRealWindow) (float32, float32)
	onPlacement     func(*fakeGeometryRealWindow) string
	onSetMaximized  func(*fakeGeometryRealWindow, bool)
	onSetFullScreen func(*fakeGeometryRealWindow, bool)
	onMinimize      func(*fakeGeometryRealWindow)
	onToggleMax     func(*fakeGeometryRealWindow)
}

func newFakeGeometryRealWindow(plat *fakeRealPlatform, opts platform.WindowOptions, h platform.Handler) *fakeGeometryRealWindow {
	return &fakeGeometryRealWindow{
		fakeRealWindow: &fakeRealWindow{
			plat:   plat,
			opts:   opts,
			h:      h,
			width:  opts.Width,
			height: opts.Height,
			scale:  1,
		},
		state:     opts.State,
		normalW:   opts.Width,
		normalH:   opts.Height,
		placement: opts.Placement,
	}
}

func (w *fakeGeometryRealWindow) SetSize(width, height float32) {
	w.setSizeCalls = append(w.setSizeCalls, Size{Width: width, Height: height})
}

func (w *fakeGeometryRealWindow) NormalSize() (float32, float32) {
	w.normalSizeCalls++
	if w.onNormalSize != nil {
		return w.onNormalSize(w)
	}
	return w.normalW, w.normalH
}

func (w *fakeGeometryRealWindow) State() platform.WindowState {
	w.stateCalls++
	if w.onState != nil {
		return w.onState(w)
	}
	return w.state
}

func (w *fakeGeometryRealWindow) SetMaximized(maximized bool) {
	w.setMaximizedCalls = append(w.setMaximizedCalls, maximized)
	if w.onSetMaximized != nil {
		w.onSetMaximized(w, maximized)
	}
}

func (w *fakeGeometryRealWindow) SetFullScreen(fullScreen bool) {
	w.setFullScreenCalls = append(w.setFullScreenCalls, fullScreen)
	if w.onSetFullScreen != nil {
		w.onSetFullScreen(w, fullScreen)
	}
}

func (w *fakeGeometryRealWindow) Placement() string {
	w.placementCalls++
	if w.onPlacement != nil {
		return w.onPlacement(w)
	}
	return w.placement
}

func (w *fakeGeometryRealWindow) Minimize() {
	w.minimizeCalls++
	if w.onMinimize != nil {
		w.onMinimize(w)
	}
}

func (w *fakeGeometryRealWindow) ToggleMaximize() {
	w.toggleMaxCalls++
	if w.onToggleMax != nil {
		w.onToggleMax(w)
	}
}

type fakeGeometryBufferRealWindow struct {
	*fakeGeometryRealWindow
}

func (w *fakeGeometryBufferRealWindow) BufferSize() (int, int) {
	w.bufSizeCalls++
	return w.bufW, w.bufH
}

type fakeGeometrySizeLimitsRealWindow struct {
	*fakeGeometryRealWindow
	setLimitsCalls [][4]float32
	onSetLimits    func(*fakeGeometrySizeLimitsRealWindow, float32, float32, float32, float32)
}

func (w *fakeGeometrySizeLimitsRealWindow) SetSizeLimits(minW, minH, maxW, maxH float32) {
	w.setLimitsCalls = append(w.setLimitsCalls, [4]float32{minW, minH, maxW, maxH})
	if w.onSetLimits != nil {
		w.onSetLimits(w, minW, minH, maxW, maxH)
	}
}

type fakePlainStateRealWindow struct {
	*fakeRealWindow
	minimizeCalls  int
	toggleMaxCalls int
}

func (w *fakePlainStateRealWindow) Minimize()       { w.minimizeCalls++ }
func (w *fakePlainStateRealWindow) ToggleMaximize() { w.toggleMaxCalls++ }

func TestInitialWindowStateNormalization(t *testing.T) {
	cases := []struct {
		name      string
		raw       WindowState
		want      WindowState
		placement string
	}{
		{name: "normal", raw: WindowStateNormal, want: WindowStateNormal, placement: ""},
		{name: "maximized", raw: WindowStateMaximized, want: WindowStateMaximized, placement: "mac:v1:opaque"},
		{name: "fullscreen", raw: WindowStateFullScreen, want: WindowStateFullScreen, placement: "corrupt:@@@"},
		{name: "minimized_to_normal", raw: WindowStateMinimized, want: WindowStateNormal, placement: "win:v1:data"},
		{name: "unknown_to_normal", raw: WindowState(99), want: WindowStateNormal, placement: "x11:v1:raw"},
	}

	for _, tc := range cases {
		t.Run("headless/"+tc.name, func(t *testing.T) {
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Width:  400,
				Height: 300,
				State:  uint8(tc.raw),
				Root:   Div(),
			})
			defer hc.Close()
			if got := hc.win.State(); got != tc.want {
				t.Fatalf("headless initial State() = %v, want %v", got, tc.want)
			}
			wantTuple := windowStateTuple{
				state:            tc.want,
				lastNonMinimized: tc.want,
				preFullScreen:    WindowStateNormal,
			}
			if hc.win.meta.geometry.tuple != wantTuple {
				t.Fatalf("headless initial tuple = %+v, want %+v", hc.win.meta.geometry.tuple, wantTuple)
			}
		})

		t.Run("native/"+tc.name, func(t *testing.T) {
			plat := newFakeRealPlatform()
			gpuBE := &fakeGPUBackend{}
			var gotOpts platform.WindowOptions
			plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				gotOpts = opts
				return newFakeGeometryRealWindow(plat, opts, h), nil
			}
			err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
				w, err := a.OpenWindow(WindowOptions{
					Width:     500,
					Height:    360,
					State:     tc.raw,
					Placement: tc.placement,
				}, Div())
				if err != nil {
					return err
				}
				if gotOpts.State != platform.WindowState(tc.want) {
					t.Fatalf("platform.WindowOptions.State = %v, want %v", gotOpts.State, tc.want)
				}
				if gotOpts.Placement != tc.placement {
					t.Fatalf("platform.WindowOptions.Placement = %q, want %q", gotOpts.Placement, tc.placement)
				}
				if w.State() != tc.want {
					t.Fatalf("sampled native State() = %v, want %v", w.State(), tc.want)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatform: %v", err)
			}
		})
	}
}

func TestOpenWindowGeometrySampling(t *testing.T) {
	t.Run("samples_before_open_without_notifying", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var notifyCalls int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			gw := newFakeGeometryRealWindow(plat, opts, h)
			gw.state = platform.WindowStateMaximized
			gw.normalW, gw.normalH = 900, 700
			gw.placement = "mac:v1:opened"
			return gw, nil
		}
		err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{
				Width:            640,
				Height:           480,
				OnGeometryChange: func(*Cx) { notifyCalls++ },
			}, Div())
			if err != nil {
				return err
			}
			if w.State() != WindowStateMaximized {
				t.Fatalf("State() = %v, want Maximized", w.State())
			}
			gb := corebridge.AppBridge(a).(corebridge.GeometryBridge)
			dto, ok := gb.WindowGeometry(w)
			want := corebridge.WindowGeometryDTO{
				Placement:    "mac:v1:opened",
				NormalWidth:  900,
				NormalHeight: 700,
				State:        uint8(WindowStateMaximized),
			}
			if !ok || dto != want {
				t.Fatalf("DTO = (%+v, %v), want (%+v, true)", dto, ok, want)
			}
			plat.drainPosts()
			if notifyCalls != 0 {
				t.Fatalf("open sampling must not notify OnGeometryChange, got %d", notifyCalls)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("abort_during_open_sampling_closed_and_terminate", func(t *testing.T) {
		for _, mode := range []string{"closed_in_placement", "terminate_in_normal_size"} {
			t.Run(mode, func(t *testing.T) {
				plat := newFakeRealPlatform()
				gpuBE := &fakeGPUBackend{}
				var notifyCalls int
				var gw *fakeGeometryRealWindow
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					gw = newFakeGeometryRealWindow(plat, opts, h)
					if mode == "closed_in_placement" {
						gw.onPlacement = func(f *fakeGeometryRealWindow) string {
							f.h.Closed()
							return "discarded"
						}
					} else {
						gw.onNormalSize = func(*fakeGeometryRealWindow) (float32, float32) {
							plat.getAppHandler().Terminate()
							return 999, 888
						}
					}
					return gw, nil
				}
				app := NewApp()
				err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
					w, err := a.OpenWindow(WindowOptions{
						Width:            640,
						Height:           480,
						OnGeometryChange: func(*Cx) { notifyCalls++ },
					}, Div())
					if !errors.Is(err, errWindowClosedDuringOpen) || w != nil {
						t.Fatalf("OpenWindow = (%v, %v), want (nil, %v)", w, err, errWindowClosedDuringOpen)
					}
					if len(a.Windows()) != 0 {
						t.Fatalf("aborted open leaked window: %d", len(a.Windows()))
					}
					if len(gpuBE.surfaces) != 1 || gpuBE.surfaces[0].closeCnt != 1 {
						t.Fatalf("aborted open must release surface: surfaces=%d", len(gpuBE.surfaces))
					}
					if gw.closeCnt != 1 {
						t.Fatalf("aborted open must close native window, closeCnt=%d", gw.closeCnt)
					}
					return nil
				})
				if err != nil {
					t.Fatalf("runWithPlatform: %v", err)
				}
				if notifyCalls != 0 {
					t.Fatalf("aborted open notified %d times", notifyCalls)
				}
			})
		}
	})

	t.Run("plain_window_without_geometry_capability_falls_back_to_viewport", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			return &fakeRealWindow{plat: plat, opts: opts, h: h, width: 720, height: 540, scale: 1}, nil
		}
		err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{
				Width:     640,
				Height:    480,
				State:     WindowStateMaximized,
				Placement: "ignored:by:plain",
			}, Div())
			if err != nil {
				return err
			}
			if w.State() != WindowStateNormal {
				t.Fatalf("plain window State() = %v, want Normal", w.State())
			}
			dto, ok := corebridge.AppBridge(a).(corebridge.GeometryBridge).WindowGeometry(w)
			want := corebridge.WindowGeometryDTO{
				Placement:    "",
				NormalWidth:  720,
				NormalHeight: 540,
				State:        uint8(WindowStateNormal),
			}
			if !ok || dto != want {
				t.Fatalf("plain window DTO = (%+v, %v), want (%+v, true)", dto, ok, want)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("invalid_native_state_enum_normalizes_to_normal", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			gw := newFakeGeometryRealWindow(plat, opts, h)
			gw.state = platform.WindowState(99)
			return gw, nil
		}
		err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{Width: 640, Height: 480}, Div())
			if err != nil {
				return err
			}
			if w.State() != WindowStateNormal {
				t.Fatalf("invalid native state 99 normalized to %v, want Normal", w.State())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

// TestHiddenInitialStateTransition verifies the documented a1 -> a2 transition
// state T2 (A5, ADR-066 §4.6, D2575):
//   - a1 leaves internal/platform/** untouched and does not seed confirmed state
//     from WindowOptions.State.
//   - When an initially Hidden window requesting Maximized or FullScreen is
//     closed before first show while the backend still reports Normal, core
//     reports State() == Normal and DTO.State == Normal.
//   - Exit condition: in M2.4-pre2-a2, desktop backends return normalized restore
//     state prior to first show.
func TestHiddenInitialStateTransition(t *testing.T) {
	for _, reqState := range []WindowState{WindowStateMaximized, WindowStateFullScreen} {
		t.Run(reqState.String(), func(t *testing.T) {
			plat := newFakeRealPlatform()
			gpuBE := &fakeGPUBackend{}
			var gotOpts platform.WindowOptions
			var notifyCalls int
			plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				gotOpts = opts
				gw := newFakeGeometryRealWindow(plat, opts, h)
				// Simulate current pre-a2 backend reporting Normal before first show.
				gw.state = platform.WindowStateNormal
				return gw, nil
			}
			app := NewApp()
			var win *Window
			err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
				var werr error
				win, werr = a.OpenWindow(WindowOptions{
					Width:            700,
					Height:           500,
					Hidden:           true,
					State:            reqState,
					OnGeometryChange: func(*Cx) { notifyCalls++ },
				}, Div())
				if werr != nil {
					return werr
				}
				if !gotOpts.Hidden || gotOpts.State != platform.WindowState(reqState) {
					t.Fatalf("platOpts = {Hidden:%v State:%v}, want {true %v}", gotOpts.Hidden, gotOpts.State, reqState)
				}
				if win.State() != WindowStateNormal {
					t.Fatalf("T2 violation: core must not seed requested %v before backend confirmation, got %v", reqState, win.State())
				}
				win.Close()
				dto, ok := corebridge.AppBridge(a).(corebridge.GeometryBridge).WindowGeometry(win)
				want := corebridge.WindowGeometryDTO{
					NormalWidth:  700,
					NormalHeight: 500,
					State:        uint8(WindowStateNormal),
				}
				if !ok || dto != want {
					t.Fatalf("pre-show closed DTO = (%+v, %v), want (%+v, true)", dto, ok, want)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatform: %v", err)
			}
			if notifyCalls != 0 {
				t.Fatalf("hidden open+close must not notify OnGeometryChange, got %d", notifyCalls)
			}
		})
	}
}

func TestNativeGeometryEvents(t *testing.T) {
	t.Run("resized_state_only_and_physical_only_and_logical_change", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var gw *fakeGeometryBufferRealWindow
		var notifyCalls int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			base := newFakeGeometryRealWindow(plat, opts, h)
			base.bufW, base.bufH = 640, 480
			gw = &fakeGeometryBufferRealWindow{fakeGeometryRealWindow: base}
			return gw, nil
		}
		err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{
				Width:            640,
				Height:           480,
				OnGeometryChange: func(*Cx) { notifyCalls++ },
			}, Div().Style(NewStyle().Width(100).Height(80).Build()))
			if err != nil {
				return err
			}
			// Initial frame establishes clean baseline.
			gw.h.Frame(platform.FrameInfo{})
			plat.drainPosts()
			surf := gpuBE.surfaces[0]
			cfgBefore := surf.configureCnt
			layoutsBefore := w.pipeline.counters.Layouts

			// 1. Same logical & physical size, only native state changed:
			//    must sample BEFORE !changed early exit, notify once, and skip layout dirtying.
			gw.state = platform.WindowStateMaximized
			gw.h.Resized(640, 480, 1)
			plat.drainPosts()
			if w.State() != WindowStateMaximized {
				t.Fatalf("State() = %v, want Maximized", w.State())
			}
			if notifyCalls != 1 {
				t.Fatalf("state-only Resized notifyCalls = %d, want 1", notifyCalls)
			}
			if w.pipeline.counters.Layouts != layoutsBefore {
				t.Fatalf("state-only Resized dirtied layout: %d -> %d", layoutsBefore, w.pipeline.counters.Layouts)
			}

			// 2. Physical buffer size changed only (logical size, scale, geometry snapshot unchanged):
			//    must NOT notify OnGeometryChange, but MUST reconfigure Surface on next frame.
			gw.bufW, gw.bufH = 1280, 960
			gw.h.Resized(640, 480, 1)
			plat.drainPosts()
			if notifyCalls != 1 {
				t.Fatalf("physical-only Resized unexpectedly notified: %d", notifyCalls)
			}
			gw.h.Frame(platform.FrameInfo{})
			if surf.configureCnt != cfgBefore+1 || surf.lastCfgW != 1280 || surf.lastCfgH != 960 {
				t.Fatalf("physical-only Resized did not reconfigure surface: cnt=%d (%dx%d)",
					surf.configureCnt, surf.lastCfgW, surf.lastCfgH)
			}

			// 3. Logical size change notifies even when geometry NormalSize/State/Placement stay equal.
			gw.h.Resized(720, 500, 1)
			plat.drainPosts()
			if notifyCalls != 2 {
				t.Fatalf("logical Resized notifyCalls = %d, want 2", notifyCalls)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("state_changed_moved_and_visibility_events", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var gw *fakeGeometryRealWindow
		var notifyCalls int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			gw = newFakeGeometryRealWindow(plat, opts, h)
			gw.placement = "p0"
			return gw, nil
		}
		err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{
				Width:            640,
				Height:           480,
				OnGeometryChange: func(*Cx) { notifyCalls++ },
			}, Div())
			if err != nil {
				return err
			}
			gb := corebridge.AppBridge(a).(corebridge.GeometryBridge)

			// StateChanged with no actual change -> 0 notifications.
			gw.h.StateChanged()
			plat.drainPosts()
			if notifyCalls != 0 {
				t.Fatalf("unchanged StateChanged notified %d times", notifyCalls)
			}

			// StateChanged with FullScreen -> notifies once.
			gw.state = platform.WindowStateFullScreen
			gw.h.StateChanged()
			plat.drainPosts()
			if w.State() != WindowStateFullScreen || notifyCalls != 1 {
				t.Fatalf("StateChanged: state=%v notify=%d, want FullScreen/1", w.State(), notifyCalls)
			}

			// Moved samples Placement() with sampleState=false and always notifies (even if placement unchanged).
			gw.state = platform.WindowStateNormal // must NOT be sampled by Moved
			gw.h.Moved()
			plat.drainPosts()
			if w.State() != WindowStateFullScreen {
				t.Fatalf("Moved must not sample State, got %v", w.State())
			}
			if notifyCalls != 2 {
				t.Fatalf("Moved with unchanged placement must still notify: got %d, want 2", notifyCalls)
			}
			gw.placement = "p1"
			gw.h.Moved()
			plat.drainPosts()
			if dto, _ := gb.WindowGeometry(w); dto.Placement != "p1" || notifyCalls != 3 {
				t.Fatalf("Moved updated placement=%q notify=%d, want p1/3", dto.Placement, notifyCalls)
			}

			// VisibilityChanged(false): sampleState=false, does not mutate Window.hidden, notifies on placement change.
			gw.placement = "p2"
			gw.h.VisibilityChanged(false)
			plat.drainPosts()
			if w.hidden || w.State() != WindowStateFullScreen || notifyCalls != 4 {
				t.Fatalf("VisibilityChanged(false): hidden=%v state=%v notify=%d", w.hidden, w.State(), notifyCalls)
			}

			// VisibilityChanged(true): sampleState=true, updates State to Normal, does not mutate Window.hidden.
			gw.state = platform.WindowStateNormal
			gw.h.VisibilityChanged(true)
			plat.drainPosts()
			if w.hidden || w.State() != WindowStateNormal || notifyCalls != 5 {
				t.Fatalf("VisibilityChanged(true): hidden=%v state=%v notify=%d", w.hidden, w.State(), notifyCalls)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("reentrant_close_during_sampling_discards_local_and_suppresses_notify", func(t *testing.T) {
		for _, event := range []string{"Resized", "StateChanged", "Moved", "VisibilityChanged"} {
			t.Run(event, func(t *testing.T) {
				plat := newFakeRealPlatform()
				gpuBE := &fakeGPUBackend{}
				var gw *fakeGeometryRealWindow
				var notifyCalls int
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					gw = newFakeGeometryRealWindow(plat, opts, h)
					gw.state = platform.WindowStateMaximized
					gw.normalW, gw.normalH = 800, 600
					gw.placement = "before"
					return gw, nil
				}
				err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
					w, err := a.OpenWindow(WindowOptions{
						Width:            640,
						Height:           480,
						OnGeometryChange: func(*Cx) { notifyCalls++ },
					}, Div())
					if err != nil {
						return err
					}
					armed := true
					gw.onPlacement = func(f *fakeGeometryRealWindow) string {
						if armed {
							armed = false
							// During reentrant close, freeze a distinct valid value, then return stale outer value.
							f.normalW, f.normalH = 777, 555
							f.placement = "frozen-at-close"
							f.h.Closed()
							return "stale-outer-must-be-discarded"
						}
						return f.placement
					}
					gw.state = platform.WindowStateNormal
					switch event {
					case "Resized":
						gw.h.Resized(900, 700, 1)
					case "StateChanged":
						gw.h.StateChanged()
					case "Moved":
						gw.h.Moved()
					case "VisibilityChanged":
						gw.h.VisibilityChanged(true)
					}
					plat.drainPosts()
					if !w.Closed() {
						t.Fatal("expected reentrant close to close window")
					}
					dto, ok := corebridge.AppBridge(a).(corebridge.GeometryBridge).WindowGeometry(w)
					want := corebridge.WindowGeometryDTO{
						Placement:    "frozen-at-close",
						NormalWidth:  777,
						NormalHeight: 555,
						State:        uint8(WindowStateMaximized),
					}
					if !ok || dto != want {
						t.Fatalf("%s reentrant close DTO = (%+v, %v), want (%+v, true)", event, dto, ok, want)
					}
					if notifyCalls != 0 {
						t.Fatalf("%s reentrant close must not notify OnGeometryChange, got %d", event, notifyCalls)
					}
					return nil
				})
				if err != nil {
					t.Fatalf("runWithPlatform: %v", err)
				}
			})
		}
	})
}

func TestInvalidNormalSizeKeepsLast(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}
	var gw *fakeGeometryRealWindow
	var notifyCalls int
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		gw = newFakeGeometryRealWindow(plat, opts, h)
		gw.normalW, gw.normalH = 800, 600
		return gw, nil
	}
	err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		w, err := a.OpenWindow(WindowOptions{
			Width:            640,
			Height:           480,
			OnGeometryChange: func(*Cx) { notifyCalls++ },
		}, Div())
		if err != nil {
			return err
		}
		gb := corebridge.AppBridge(a).(corebridge.GeometryBridge)

		nan := float32(math.NaN())
		posInf := float32(math.Inf(1))
		negInf := float32(math.Inf(-1))
		invalidPairs := [][2]float32{
			{0, 600},
			{800, 0},
			{-10, 600},
			{800, -5},
			{900, nan},
			{nan, 700},
			{posInf, 600},
			{900, negInf},
		}
		for _, pair := range invalidPairs {
			gw.normalW, gw.normalH = pair[0], pair[1]
			gw.h.StateChanged()
			plat.drainPosts()
			dto, ok := gb.WindowGeometry(w)
			if !ok || dto.NormalWidth != 800 || dto.NormalHeight != 600 {
				t.Fatalf("invalid NormalSize %v corrupted saved pair to (%v, %v)", pair, dto.NormalWidth, dto.NormalHeight)
			}
			if notifyCalls != 0 {
				t.Fatalf("invalid NormalSize %v should not notify, got %d", pair, notifyCalls)
			}
		}

		// Valid pair updates both dimensions and notifies once.
		gw.normalW, gw.normalH = 1024, 768
		gw.h.StateChanged()
		plat.drainPosts()
		dto, ok := gb.WindowGeometry(w)
		if !ok || dto.NormalWidth != 1024 || dto.NormalHeight != 768 || notifyCalls != 1 {
			t.Fatalf("valid NormalSize update: dto=%+v ok=%v notify=%d", dto, ok, notifyCalls)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

func TestWindowGeometryCloseFreeze(t *testing.T) {
	t.Run("active_window_freezes_before_deactivate_and_preserves_confirmed_state", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var gw *fakeGeometryRealWindow
		var win *Window
		var gb corebridge.GeometryBridge
		var activeDeactivateDTO corebridge.WindowGeometryDTO
		var activeDeactivateOK bool
		var sawDeactivate, sawClosed bool
		var notifyCalls int

		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			gw = newFakeGeometryRealWindow(plat, opts, h)
			gw.state = platform.WindowStateMaximized
			gw.normalW, gw.normalH = 800, 600
			gw.placement = "initial"
			return gw, nil
		}
		err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			gb = corebridge.AppBridge(a).(corebridge.GeometryBridge)
			var werr error
			win, werr = a.OpenWindow(WindowOptions{
				Width:  640,
				Height: 480,
				OnActiveChange: func(_ *Cx, active bool) {
					if !active {
						sawDeactivate = true
						activeDeactivateDTO, activeDeactivateOK = gb.WindowGeometry(win)
					}
				},
				OnGeometryChange: func(*Cx) { notifyCalls++ },
				OnClosed:         func() { sawClosed = true },
			}, Div())
			if werr != nil {
				return werr
			}
			gw.h.FocusChanged(true)

			// Simulate backend teardown changing State() to Normal while refreshing NormalSize/Placement.
			gw.state = platform.WindowStateNormal
			gw.normalW, gw.normalH = 910, 620
			gw.placement = "win:v1:frozen"
			win.Close()
			plat.drainPosts()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		want := corebridge.WindowGeometryDTO{
			Placement:    "win:v1:frozen",
			NormalWidth:  910,
			NormalHeight: 620,
			State:        uint8(WindowStateMaximized),
		}
		if !sawDeactivate || !activeDeactivateOK || activeDeactivateDTO != want {
			t.Fatalf("OnActiveChange(false) DTO = (%+v, %v, saw=%v), want (%+v, true, true)",
				activeDeactivateDTO, activeDeactivateOK, sawDeactivate, want)
		}
		if !sawClosed || notifyCalls != 0 {
			t.Fatalf("sawClosed=%v notifyCalls=%d, want true/0", sawClosed, notifyCalls)
		}
		if win.State() != WindowStateMaximized {
			t.Fatalf("closed State() = %v, want Maximized", win.State())
		}
	})

	t.Run("active_window_close_sampling_panic_still_deactivates_releases_surface_and_destroys_core", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var gw *fakeGeometryRealWindow
		var win *Window
		var deactivateCalls, closedCalls, notifyCalls int

		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			gw = newFakeGeometryRealWindow(plat, opts, h)
			gw.state = platform.WindowStateMaximized
			gw.normalW, gw.normalH = 800, 600
			gw.placement = "kept-before-panic"
			return gw, nil
		}
		app := NewApp()
		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			_ = app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
				var werr error
				win, werr = a.OpenWindow(WindowOptions{
					Width:  640,
					Height: 480,
					OnActiveChange: func(_ *Cx, active bool) {
						if !active {
							deactivateCalls++
						}
					},
					OnGeometryChange: func(*Cx) { notifyCalls++ },
					OnClosed:         func() { closedCalls++ },
				}, Div())
				if werr != nil {
					return werr
				}
				gw.h.FocusChanged(true)
				if !win.Active() {
					t.Fatal("expected active window before close")
				}
				gw.normalW, gw.normalH = 999, 888
				gw.onPlacement = func(*fakeGeometryRealWindow) string {
					panic("close-geometry-sample-boom")
				}
				win.Close()
				return nil
			})
		}()

		if gotPanic != "close-geometry-sample-boom" {
			t.Fatalf("recovered panic = %#v, want close-geometry-sample-boom", gotPanic)
		}
		if deactivateCalls != 1 || win.Active() {
			t.Fatalf("active cleanup skipped on geomPanic: deactivateCalls=%d active=%v", deactivateCalls, win.Active())
		}
		if len(gpuBE.surfaces) != 1 || gpuBE.surfaces[0].closeCnt != 1 {
			t.Fatalf("surface release skipped on geomPanic: surfaces=%d", len(gpuBE.surfaces))
		}
		if !win.Closed() || win.host.state != realWinClosed || len(app.Windows()) != 0 {
			t.Fatalf("destroyCore incomplete: closed=%v state=%v wins=%d", win.Closed(), win.host.state, len(app.Windows()))
		}
		if closedCalls != 0 || notifyCalls != 0 {
			t.Fatalf("priorPanic must skip OnClosed and never notify geometry: closed=%d notify=%d", closedCalls, notifyCalls)
		}
		dto, ok := corebridge.AppBridge(app).(corebridge.GeometryBridge).WindowGeometry(win)
		want := corebridge.WindowGeometryDTO{
			Placement:    "kept-before-panic",
			NormalWidth:  800,
			NormalHeight: 600,
			State:        uint8(WindowStateMaximized),
		}
		if !ok || dto != want {
			t.Fatalf("panicking close sampling corrupted previous snapshot: got (%+v, %v), want (%+v, true)", dto, ok, want)
		}
	})

	t.Run("stopping_shutdown_close_still_samples_via_acquire_window_outbound", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var gw *fakeGeometryRealWindow
		var win *Window
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			gw = newFakeGeometryRealWindow(plat, opts, h)
			gw.state = platform.WindowStateMaximized
			gw.normalW, gw.normalH = 800, 600
			gw.placement = "before-shutdown"
			return gw, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var werr error
			win, werr = a.OpenWindow(WindowOptions{Width: 640, Height: 480}, Div())
			if werr != nil {
				return werr
			}
			// Update backend values just before shutdown teardown runs under hostStopping.
			gw.normalW, gw.normalH = 950, 650
			gw.placement = "at-stopping-close"
			plat.getAppHandler().Terminate()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		dto, ok := corebridge.AppBridge(app).(corebridge.GeometryBridge).WindowGeometry(win)
		want := corebridge.WindowGeometryDTO{
			Placement:    "at-stopping-close",
			NormalWidth:  950,
			NormalHeight: 650,
			State:        uint8(WindowStateMaximized),
		}
		if !ok || dto != want {
			t.Fatalf("stopping close DTO = (%+v, %v), want (%+v, true)", dto, ok, want)
		}
	})

	t.Run("bare_headless_window_close_freezes_derived_normal_size", func(t *testing.T) {
		app := NewApp()
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		pipe.viewWidth = 1000
		pipe.viewHeight = 800
		w := &Window{
			id:       nextWindowID.Add(1),
			app:      app,
			pipeline: pipe,
			headless: true,
			meta: windowMeta{
				minSize: Size{Width: 300, Height: 200},
				maxSize: Size{Width: 700, Height: 500},
				geometry: windowGeometryState{
					tuple: windowStateTuple{
						state:            WindowStateMaximized,
						lastNonMinimized: WindowStateMaximized,
						preFullScreen:    WindowStateNormal,
					},
				},
			},
		}
		w.async.init()
		app.windows = append(app.windows, w)

		// Close via App.closeApp -> closeBareWindowCollectPanic (no closeSelf).
		app.closeApp()
		dto, ok := corebridge.AppBridge(app).(corebridge.GeometryBridge).WindowGeometry(w)
		want := corebridge.WindowGeometryDTO{
			NormalWidth:  700,
			NormalHeight: 500,
			State:        uint8(WindowStateMaximized),
		}
		if !ok || dto != want {
			t.Fatalf("bare headless close DTO = (%+v, %v), want (%+v, true)", dto, ok, want)
		}
	})
}

func TestWindowStateMethodsAdmission(t *testing.T) {
	t.Run("nil_closed_and_stopping_are_safe_noops", func(t *testing.T) {
		var nilW *Window
		if nilW.State() != WindowStateNormal {
			t.Fatalf("nil.State() = %v, want Normal", nilW.State())
		}
		nilW.SetMaximized(true)
		nilW.SetFullScreen(true)
		nilW.Minimize()
		nilW.ToggleMaximize()

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			State:  uint8(WindowStateMaximized),
			Root:   Div(),
		})
		w := hc.win
		hc.Close()
		if w.State() != WindowStateMaximized {
			t.Fatalf("closed State() = %v, want Maximized", w.State())
		}
		w.SetMaximized(false)
		w.SetFullScreen(true)
		w.Minimize()
		w.ToggleMaximize()
		if w.State() != WindowStateMaximized {
			t.Fatalf("closed write methods mutated State() to %v", w.State())
		}

		// Stopping host with w.host == nil directly exercises admitWindowOutbound() == outboundDenied.
		app := NewApp()
		defer app.closeApp()
		hcStop := newHeadlessCore(corebridge.HeadlessConfig{App: app, Width: 400, Height: 300, Root: Div()})
		defer hcStop.Close()
		stoppingHost := &realAppHost{app: app}
		stoppingHost.stopPhase.Store(uint32(hostStopping))
		app.host.Store(stoppingHost)
		defer app.host.Store(nil)

		hcStop.win.SetMaximized(true)
		hcStop.win.SetFullScreen(true)
		hcStop.win.Minimize()
		hcStop.win.ToggleMaximize()
		if len(hcStop.win.meta.geometry.headlessReqs) != 0 || hcStop.win.meta.geometry.flushQueued {
			t.Fatalf("stopping host admitted headless state requests: reqs=%v queued=%v",
				hcStop.win.meta.geometry.headlessReqs, hcStop.win.meta.geometry.flushQueued)
		}
	})

	t.Run("hidden_headless_window_ignores_public_state_requests", func(t *testing.T) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			State:  uint8(WindowStateMaximized),
			Root:   Div(),
		})
		defer hc.Close()
		w := hc.win
		w.Hide()

		w.SetMaximized(false)
		w.SetFullScreen(true)
		w.Minimize()
		w.ToggleMaximize()
		if len(w.meta.geometry.headlessReqs) != 0 || w.meta.geometry.flushQueued {
			t.Fatalf("hidden headless window admitted state requests: reqs=%v queued=%v",
				w.meta.geometry.headlessReqs, w.meta.geometry.flushQueued)
		}
		if w.State() != WindowStateMaximized {
			t.Fatalf("hidden headless window State() mutated to %v", w.State())
		}
	})

	t.Run("plain_native_forwards_minimize_and_toggle_ignores_geometry_window_methods", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var pw *fakePlainStateRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			pw = &fakePlainStateRealWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
			}
			return pw, nil
		}
		err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{Width: 500, Height: 400}, Div())
			if err != nil {
				return err
			}
			w.SetMaximized(true)
			w.SetFullScreen(true)
			w.Minimize()
			w.ToggleMaximize()
			if pw.minimizeCalls != 1 || pw.toggleMaxCalls != 1 {
				t.Fatalf("plain native calls: minimize=%d toggle=%d, want 1/1", pw.minimizeCalls, pw.toggleMaxCalls)
			}
			if w.State() != WindowStateNormal {
				t.Fatalf("plain native State() = %v, want Normal", w.State())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("native_synchronous_callbacks_and_no_optimistic_writeback", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var gw *fakeGeometryRealWindow
		var notifyCalls int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			gw = newFakeGeometryRealWindow(plat, opts, h)
			return gw, nil
		}
		err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{
				Width:            640,
				Height:           480,
				OnGeometryChange: func(*Cx) { notifyCalls++ },
			}, Div())
			if err != nil {
				return err
			}

			// 1. Plain request with no synchronous callback does NOT optimistically change State().
			w.SetMaximized(true)
			if w.State() != WindowStateNormal || len(gw.setMaximizedCalls) != 1 || !gw.setMaximizedCalls[0] {
				t.Fatalf("SetMaximized(true) must not optimistically mutate State(): state=%v calls=%v", w.State(), gw.setMaximizedCalls)
			}

			// 2. Synchronous StateChanged inside SetMaximized(true).
			gw.onSetMaximized = func(f *fakeGeometryRealWindow, maximized bool) {
				if maximized {
					f.state = platform.WindowStateMaximized
					f.h.StateChanged()
				}
			}
			w.SetMaximized(true)
			if w.State() != WindowStateMaximized {
				t.Fatalf("sync StateChanged inside SetMaximized: state=%v, want Maximized", w.State())
			}
			plat.drainPosts()
			if notifyCalls != 1 {
				t.Fatalf("notifyCalls = %d, want 1", notifyCalls)
			}

			// 3. Synchronous Resized inside SetFullScreen(true).
			gw.onSetFullScreen = func(f *fakeGeometryRealWindow, fs bool) {
				if fs {
					f.state = platform.WindowStateFullScreen
					f.h.Resized(1920, 1080, 1)
				}
			}
			w.SetFullScreen(true)
			if w.State() != WindowStateFullScreen || w.Size() != (Size{Width: 1920, Height: 1080}) {
				t.Fatalf("sync Resized inside SetFullScreen: state=%v size=%+v", w.State(), w.Size())
			}
			plat.drainPosts()
			if notifyCalls != 2 {
				t.Fatalf("notifyCalls = %d, want 2", notifyCalls)
			}

			// 4. Synchronous Closed inside Minimize(): freezes state and never revives notification.
			gw.onMinimize = func(f *fakeGeometryRealWindow) {
				f.h.Closed()
			}
			w.Minimize()
			plat.drainPosts()
			if !w.Closed() || w.State() != WindowStateFullScreen {
				t.Fatalf("sync Closed inside Minimize: closed=%v state=%v", w.Closed(), w.State())
			}
			if notifyCalls != 2 {
				t.Fatalf("sync Closed must not revive geometry notification: notifyCalls=%d, want 2", notifyCalls)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("off_ui_thread_panics_under_ambi_dev_or_race", func(t *testing.T) {
		if unsafe.Sizeof(threadGuard{}) == 0 {
			t.Skip("UI-thread check active only under ambi_dev or race builds")
		}
		hc := newHeadlessCore(corebridge.HeadlessConfig{Width: 400, Height: 300, Root: Div()})
		defer hc.Close()
		w := hc.win

		checks := []struct {
			op string
			fn func()
		}{
			{"Window.State", func() { _ = w.State() }},
			{"Window.SetMaximized", func() { w.SetMaximized(true) }},
			{"Window.SetFullScreen", func() { w.SetFullScreen(true) }},
			{"Window.Minimize", func() { w.Minimize() }},
			{"Window.ToggleMaximize", func() { w.ToggleMaximize() }},
		}
		for _, tc := range checks {
			var pv any
			var wg sync.WaitGroup
			wg.Go(func() {
				defer func() { pv = recover() }()
				tc.fn()
			})
			wg.Wait()
			want := lifecyclePhaseError{op: tc.op, phase: "non-UI thread"}
			if pv != want {
				t.Errorf("off-UI-thread %s panic = %#v, want %#v", tc.op, pv, want)
			}
		}
	})
}

type fakeModalScopeWindow struct {
	*fakeRealWindow
	name             string
	log              *[]string
	localScope       platform.ModalBlockScope
	effectsApplied   bool
	scopeCalls       []platform.ModalBlockScope
	blockedCalls     []bool
	attentionCnt     int
	showNoActCnt     int
	onSetScope       func(w *fakeModalScopeWindow, scope platform.ModalBlockScope)
	onAttention      func(w *fakeModalScopeWindow)
	onShowNoActivate func(w *fakeModalScopeWindow)
	onActivate       func(w *fakeModalScopeWindow)
	onHide           func(w *fakeModalScopeWindow)
	onClose          func(w *fakeModalScopeWindow)
}

func (w *fakeModalScopeWindow) recordModal(ev string) {
	if w.log != nil {
		*w.log = append(*w.log, w.name+":"+ev)
	}
}

func (w *fakeModalScopeWindow) SetModalBlocked(blocked bool) {
	w.blockedCalls = append(w.blockedCalls, blocked)
	if blocked {
		w.SetModalBlockScope(platform.ModalBlockAppExternal)
	} else {
		w.SetModalBlockScope(platform.ModalBlockNone)
	}
}

func (w *fakeModalScopeWindow) SetModalBlockScope(scope platform.ModalBlockScope) {
	if w.localScope == scope {
		return
	}
	prev := w.localScope
	w.localScope = scope
	done := false
	defer func() {
		if !done && w.localScope == scope {
			w.localScope = prev
		}
	}()
	w.scopeCalls = append(w.scopeCalls, scope)
	w.recordModal("scope=" + fakeScopeName(scope))
	if w.onSetScope != nil {
		w.onSetScope(w, scope)
	}
	w.effectsApplied = true
	done = true
}

func (w *fakeModalScopeWindow) ModalAttention() {
	w.attentionCnt++
	w.recordModal("attention")
	if w.onAttention != nil {
		w.onAttention(w)
	}
}

func (w *fakeModalScopeWindow) ShowWithoutActivating() {
	w.showNoActCnt++
	w.recordModal("show_no_activate")
	if w.onShowNoActivate != nil {
		w.onShowNoActivate(w)
	}
}

func (w *fakeModalScopeWindow) Activate() {
	w.activateCnt++
	w.recordModal("activate")
	if w.onActivate != nil {
		w.onActivate(w)
	}
}

func (w *fakeModalScopeWindow) Hide() {
	w.hideCnt++
	w.recordModal("hide")
	if w.onHide != nil {
		w.onHide(w)
	}
}

func (w *fakeModalScopeWindow) Close() {
	if w.closed {
		return
	}
	w.recordModal("close")
	if w.onClose != nil {
		w.onClose(w)
	}
	w.fakeRealWindow.Close()
}

type fakeModalLegacyWindow struct {
	*fakeRealWindow
	name         string
	log          *[]string
	blocked      bool
	blockedCalls []bool
	attentionCnt int
	onSetBlocked func(w *fakeModalLegacyWindow, blocked bool)
	onActivate   func(w *fakeModalLegacyWindow)
	onHide       func(w *fakeModalLegacyWindow)
}

func (w *fakeModalLegacyWindow) recordModal(ev string) {
	if w.log != nil {
		*w.log = append(*w.log, w.name+":"+ev)
	}
}

func (w *fakeModalLegacyWindow) SetModalBlocked(blocked bool) {
	if w.blocked == blocked {
		return
	}
	prev := w.blocked
	w.blocked = blocked
	done := false
	defer func() {
		if !done && w.blocked == blocked {
			w.blocked = prev
		}
	}()
	w.blockedCalls = append(w.blockedCalls, blocked)
	if blocked {
		w.recordModal("blocked=true")
	} else {
		w.recordModal("blocked=false")
	}
	if w.onSetBlocked != nil {
		w.onSetBlocked(w, blocked)
	}
	done = true
}

func (w *fakeModalLegacyWindow) ModalAttention() {
	w.attentionCnt++
	w.recordModal("attention")
}

func (w *fakeModalLegacyWindow) Activate() {
	w.activateCnt++
	w.recordModal("activate")
	if w.onActivate != nil {
		w.onActivate(w)
	}
}

func (w *fakeModalLegacyWindow) Hide() {
	w.hideCnt++
	w.recordModal("hide")
	if w.onHide != nil {
		w.onHide(w)
	}
}

func fakeScopeName(s platform.ModalBlockScope) string {
	switch s {
	case platform.ModalBlockNone:
		return "none"
	case platform.ModalBlockDirectSheetHost:
		return "direct_sheet"
	case platform.ModalBlockDescendantNonSheet:
		return "desc_non_sheet"
	case platform.ModalBlockAppExternal:
		return "app_external"
	default:
		return "unknown"
	}
}

var (
	_ platform.ModalWindow             = (*fakeModalScopeWindow)(nil)
	_ platform.ModalBlockScopeWindow   = (*fakeModalScopeWindow)(nil)
	_ platform.NonActivatingShowWindow = (*fakeModalScopeWindow)(nil)
	_ platform.ModalWindow             = (*fakeModalLegacyWindow)(nil)
)
