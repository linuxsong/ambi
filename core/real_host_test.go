package core

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
				if win, ok := w.(*Window); ok {
					win.Close()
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

	t.Run("RollbackFFITrippedAndSecondaryRemovePanic", func(t *testing.T) {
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

		// 2) ActiveFFITripped() during OnWindowAdded short-circuits rollbackFailedOpen with 0 native teardown.
		func() {
			var order2 []string
			plat2 := newFakeRealPlatform()
			gpuBE2 := &fakeGPUBackend{order: &order2}
			plat2.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				return &fakeRealWindow{plat: plat2, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1, order: &order2}, nil
			}
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			app2 := NewApp()
			var onClosedCnt int
			hook2 := &realTestAgentHook{
				onAdded: func(any) {
					g.Catch("ffi-during-open")
					panic("ffi-open-unwind")
				},
			}
			if _, err := corebridge.AppBridge(app2).AttachAgentHook(hook2); err != nil {
				t.Fatalf("AttachAgentHook: %v", err)
			}
			err = app2.runWithPlatform(plat2, func() (gpuBackend, error) { return gpuBE2, nil }, func(a *App) error {
				var gotPanic any
				func() {
					defer func() { gotPanic = recover() }()
					_, _ = a.OpenWindow(WindowOptions{
						Width:    200,
						Height:   120,
						OnClosed: func() { onClosedCnt++ },
					}, Div())
				}()
				if gotPanic != "ffi-open-unwind" {
					t.Fatalf("got panic %#v, want ffi-open-unwind", gotPanic)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatform (ffi tripped): %v", err)
			}
			if len(order2) != 0 || gpuBE2.closeCnt != 0 || onClosedCnt != 0 {
				t.Fatalf("FFI-tripped rollback ran teardown: order=%v gpuClose=%d onClosed=%d", order2, gpuBE2.closeCnt, onClosedCnt)
			}
		}()

		// 3) P1-2: ActiveFFITripped() during rollbackFailedOpen Surface.Close aborts before PlatWindow.Close/destroyCore/GPU.Close.
		t.Run("FFITripMidRollbackSurfaceClose", func(t *testing.T) {
			var order3 []string
			plat3 := newFakeRealPlatform()
			gpuBE3 := &fakeGPUBackend{order: &order3}
			var fw3 *fakeRealWindow
			plat3.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw3 = &fakeRealWindow{plat: plat3, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1, order: &order3}
				return fw3, nil
			}
			defer platform.ResetProcessFFIFatalForTest()
			g3 := platform.NewFFIGuard(nil)
			defer g3.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g3)
			defer platform.EndActiveFFIGuard(g3)

			var removedCnt, onClosed3 int
			app3 := NewApp()
			hook3 := &realTestAgentHook{
				onAdded:   func(any) { panic("rollback-surf-trip-boom") },
				onRemoved: func(any) { removedCnt++ },
			}
			if _, herr := corebridge.AppBridge(app3).AttachAgentHook(hook3); herr != nil {
				t.Fatalf("AttachAgentHook: %v", herr)
			}
			gpuBE3.configureSurf = func(s *fakeRenderSurface) {
				s.onClose = func() {
					g3.Catch("ffi-during-rollback-surface-close")
				}
			}
			err3 := app3.runWithPlatform(plat3, func() (gpuBackend, error) { return gpuBE3, nil }, func(a *App) error {
				var gotPanic any
				func() {
					defer func() { gotPanic = recover() }()
					_, _ = a.OpenWindow(WindowOptions{Width: 200, Height: 120, OnClosed: func() { onClosed3++ }}, Div())
				}()
				if gotPanic != "rollback-surf-trip-boom" {
					t.Fatalf("got panic %#v, want rollback-surf-trip-boom", gotPanic)
				}
				return nil
			})
			if err3 != nil {
				t.Fatalf("runWithPlatform: %v", err3)
			}
			if !slices.Equal(order3, []string{"Surface.Close"}) || fw3.closeCnt != 0 || removedCnt != 0 || onClosed3 != 0 || gpuBE3.closeCnt != 0 {
				t.Fatalf("mid-rollback FFI trip did not abort teardown: order=%v winClose=%d removed=%d onClosed=%d gpuClose=%d",
					order3, fw3.closeCnt, removedCnt, onClosed3, gpuBE3.closeCnt)
			}
		})

		// 4) P1-2: ActiveFFITripped() during abortOpening Surface.Close aborts before pw.Close/GPU.Close.
		t.Run("FFITripMidAbortOpeningSurfaceClose", func(t *testing.T) {
			var order4 []string
			plat4 := newFakeRealPlatform()
			gpuBE4 := &fakeGPUBackend{order: &order4}
			var fw4 *fakeRealWindow
			plat4.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw4 = &fakeRealWindow{plat: plat4, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1, order: &order4}
				return fw4, nil
			}
			defer platform.ResetProcessFFIFatalForTest()
			g4 := platform.NewFFIGuard(nil)
			defer g4.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g4)
			defer platform.EndActiveFFIGuard(g4)

			gpuBE4.configureSurf = func(s *fakeRenderSurface) {
				s.onClose = func() {
					g4.Catch("ffi-during-abort-opening-surf-close")
				}
				if fw4 != nil {
					fw4.h.Closed()
				}
			}
			app4 := NewApp()
			err4 := app4.runWithPlatform(plat4, func() (gpuBackend, error) { return gpuBE4, nil }, func(a *App) error {
				if _, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div()); !errors.Is(werr, errWindowClosedDuringOpen) {
					t.Fatalf("abortOpening err = %v, want errWindowClosedDuringOpen", werr)
				}
				return nil
			})
			if err4 != nil {
				t.Fatalf("runWithPlatform: %v", err4)
			}
			if !slices.Equal(order4, []string{"Surface.Close"}) || fw4.closeCnt != 0 || gpuBE4.closeCnt != 0 {
				t.Fatalf("mid-abortOpening FFI trip did not abort teardown: order=%v winClose=%d gpuClose=%d",
					order4, fw4.closeCnt, gpuBE4.closeCnt)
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
			// P2-1: setup error immediately flips acceptingPosts=false and terminatePending=true.
			postAfterSetupErr = app.Post(func() {})
			if h := app.host.Load(); h != nil {
				termPendingAfterSetupErr = h.terminatePending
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
			// After safepoint Terminate: everything is torn down once and shutdownDone == true.
			h := a.host.Load()
			if !h.shutdownDone || h.terminatePending {
				t.Fatalf("post-Terminate flags shutdownDone=%v terminatePending=%v, want true/false",
					h.shutdownDone, h.terminatePending)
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
				if h.shutdownDone || !h.terminatePending {
					deferredAssertErr = errors.New("busy-phase Terminate did not set terminatePending=true & shutdownDone=false")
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
					// D4674: handleClosed MUST NOT release GPU eagerly once terminatePending is set;
					// GPU/raster/App teardown is owned solely by top-level onPlatformShutdownHook.
					h := a.host.Load()
					if gpuBE.closeCnt != 0 || h.raster == nil || !a.isAlive() || h.shutdownDone || !h.terminatePending {
						t.Fatalf("onClosed Terminate triggered premature GPU/App teardown: gpuClose=%d raster=%v alive=%v shutdownDone=%v termPending=%v",
							gpuBE.closeCnt, h.raster != nil, a.isAlive(), h.shutdownDone, h.terminatePending)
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
					w.host.endTx()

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
						if h.raster == nil || a.fonts.sys == nil || !a.isAlive() || h.shutdownDone || !h.terminatePending || plat.quitCalls.Load() < 1 {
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

		// Multiple mutations inside txDepth > 0 coalesce to at most 1 native RequestFrame,
		// and a nested handleFrame inside an outer beginTx merges needMore into outer endTx.
		w.host.beginTx()
		rootSig.Set(3)
		childSig.Set(12)
		a.SetTheme(LightTheme())
		if fw.requestFrameCnt != req {
			t.Fatalf("txDepth > 0 did not suppress intermediate RequestFrame: %d != %d", fw.requestFrameCnt, req)
		}
		// Nested Frame inside outer txDepth > 0 must NOT flush RequestFrame until outer endTx,
		// and merges needMore into wh.needsDeferredWake for the outer endTx to flush once.
		fw.h.Frame(platform.FrameInfo{})
		if fw.requestFrameCnt != req {
			t.Fatalf("nested finishFrameTx flushed RequestFrame while outer txDepth > 0: got %d, want %d", fw.requestFrameCnt, req)
		}
		w.host.endTx()
		if fw.requestFrameCnt != req+1 {
			t.Fatalf("outer endTx did not flush merged deferred wake once: got %d, want %d", fw.requestFrameCnt, req+1)
		}
		fw.h.Frame(platform.FrameInfo{})
		req = fw.requestFrameCnt

		// Nested beginTx/endTx keeps suppressing RequestFrame until outermost endTx.
		w.host.beginTx()
		w.host.beginTx()
		rootSig.Set(5)
		w.host.endTx()
		if fw.requestFrameCnt != req {
			t.Fatalf("inner endTx flushed RequestFrame while outer txDepth > 0: got %d, want %d", fw.requestFrameCnt, req)
		}
		w.host.endTx()
		if fw.requestFrameCnt != req+1 {
			t.Fatalf("outer endTx did not coalesce to 1 RequestFrame: got %d, want %d", fw.requestFrameCnt, req+1)
		}
		fw.h.Frame(platform.FrameInfo{})
		req = fw.requestFrameCnt

		// P2-2(a): Starting from needsDeferredWake == false, a nested Frame whose
		// finishFrameTx observes needMore == true (via a timer becoming due during Render)
		// propagates the wake into wh.needsDeferredWake so only the outermost endTx calls RequestFrame once.
		w.pipeline.manualClock = true
		w.pipeline.now = time.Unix(1000, 0)
		w.Run(func(cx *Cx) {
			cx.After(10*time.Millisecond, func(*Cx) {})
		})
		if w.host.needsDeferredWake || fw.requestFrameCnt != req {
			t.Fatalf("future timer unexpectedly woke before deadline: deferred=%v req=%d->%d",
				w.host.needsDeferredWake, req, fw.requestFrameCnt)
		}
		gpuBE.surfaces[0].onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
			w.pipeline.now = w.pipeline.now.Add(10 * time.Millisecond)
			return nil
		}
		w.host.beginTx()
		if w.host.needsDeferredWake {
			t.Fatal("expected needsDeferredWake == false before nested Frame")
		}
		fw.h.Frame(platform.FrameInfo{ContentLost: true})
		gpuBE.surfaces[0].onRender = nil
		if fw.requestFrameCnt != req || !w.host.needsDeferredWake {
			t.Fatalf("nested Frame due-timer wake propagation mismatch: req=%d->%d deferred=%v",
				req, fw.requestFrameCnt, w.host.needsDeferredWake)
		}
		w.host.endTx()
		if fw.requestFrameCnt != req+1 {
			t.Fatalf("outer endTx did not flush propagated due-timer wake: got %d, want %d", fw.requestFrameCnt, req+1)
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
		p1QuitsBefore := p1.quitCalls.Load()
		p2QuitsBefore := p2.quitCalls.Load()
		p2.mu.Lock()
		p2PostsBefore := p2.postCalls
		p2.mu.Unlock()
		a.host.Load().postWakeQueued.Store(false)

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
