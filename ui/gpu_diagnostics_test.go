package ui

import (
	"context"
	"errors"
	"image"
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
	"github.com/linuxsong/ambi/internal/text"
)

// scriptedPlatform implements platform.Platform, platform.FatalMessageBox,
// platform.TraySupport, and platform.TrayPanelSupport for deterministic
// end-to-end Run / Bootstrapping / recovery tests without opening OS windows
// or blocking native message boxes.
type scriptedPlatform struct {
	mu              sync.Mutex
	queue           []func()
	wake            chan struct{}
	quitCh          chan struct{}
	quitOnce        sync.Once
	quitCalled      atomic.Bool
	appHandler      platform.AppHandler
	windows         []*scriptedWindow
	trays           []*scriptedTray
	dialogs         []dialogCall
	dialogMu        sync.Mutex
	onDialog        func(title, msg string)
	nextTarget      atomic.Uintptr
	targetError     error
	requireInline   bool
	renderAbandoned atomic.Bool
}

func (p *scriptedPlatform) MarkRenderThreadAbandoned() {
	p.renderAbandoned.Store(true)
}

type dialogCall struct {
	title, message string
}

func enableFatalDialogInTest(t *testing.T) {
	t.Helper()
	prev := allowFatalDialogInTests
	allowFatalDialogInTests = true
	t.Cleanup(func() { allowFatalDialogInTests = prev })
}

func newScriptedPlatform() *scriptedPlatform {
	return &scriptedPlatform{
		wake:   make(chan struct{}, 1),
		quitCh: make(chan struct{}),
	}
}

var (
	_ platform.Platform         = (*scriptedPlatform)(nil)
	_ platform.FatalMessageBox  = (*scriptedPlatform)(nil)
	_ platform.TraySupport      = (*scriptedPlatform)(nil)
	_ platform.TrayPanelSupport = (*scriptedPlatform)(nil)
)

func (p *scriptedPlatform) Run(ready func()) error {
	if ready != nil {
		ready()
	}
	guard := time.NewTimer(10 * time.Second)
	defer guard.Stop()
	for {
		p.drain()
		select {
		case <-p.quitCh:
			p.drain()
			return nil
		case <-p.wake:
		case <-guard.C:
			return errors.New("scriptedPlatform.Run timed out")
		}
	}
}

func (p *scriptedPlatform) drain() {
	for {
		p.mu.Lock()
		if len(p.queue) == 0 {
			p.mu.Unlock()
			return
		}
		q := p.queue
		p.queue = nil
		p.mu.Unlock()
		for _, fn := range q {
			if fn != nil {
				fn()
			}
		}
	}
}

func (p *scriptedPlatform) Quit() {
	p.quitCalled.Store(true)
	p.quitOnce.Do(func() { close(p.quitCh) })
}

func (p *scriptedPlatform) Post(fn func()) {
	p.mu.Lock()
	p.queue = append(p.queue, fn)
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *scriptedPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	if p.targetError != nil {
		return nil, p.targetError
	}
	id := p.nextTarget.Add(1)
	w := &scriptedWindow{
		plat:   p,
		h:      h,
		title:  opts.Title,
		width:  opts.Width,
		height: opts.Height,
		hidden: opts.Hidden,
		target: platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: id},
	}
	p.mu.Lock()
	p.windows = append(p.windows, w)
	p.mu.Unlock()
	return w, nil
}

func (p *scriptedPlatform) DoubleClickInterval() time.Duration {
	return platform.DefaultDoubleClickInterval
}
func (p *scriptedPlatform) ReadClipboard() (string, bool)                                          { return "", false }
func (p *scriptedPlatform) WriteClipboard(string)                                                  {}
func (p *scriptedPlatform) OpenFiles(context.Context, platform.OpenOptions, func([]string, error)) {}
func (p *scriptedPlatform) SaveFile(context.Context, platform.SaveOptions, func(string, error))    {}
func (p *scriptedPlatform) SetMenus([]platform.Menu, func(string))                                 {}
func (p *scriptedPlatform) MotionMode(bool) platform.MotionMode                                    { return platform.MotionInstant }
func (p *scriptedPlatform) DarkAppearance() bool                                                   { return false }
func (p *scriptedPlatform) WatchAppearance(func())                                                 {}
func (p *scriptedPlatform) SetAppHandler(h platform.AppHandler)                                    { p.appHandler = h }

func (p *scriptedPlatform) ShowFatalMessage(title, message string) {
	p.dialogMu.Lock()
	p.dialogs = append(p.dialogs, dialogCall{title: title, message: message})
	cb := p.onDialog
	p.dialogMu.Unlock()
	if cb != nil {
		cb(title, message)
	}
}

func (p *scriptedPlatform) dialogCalls() []dialogCall {
	p.dialogMu.Lock()
	defer p.dialogMu.Unlock()
	return append([]dialogCall(nil), p.dialogs...)
}

func (p *scriptedPlatform) NewTray(spec platform.TraySpec, h platform.TrayHandler) (platform.Tray, error) {
	t := &scriptedTray{plat: p, spec: spec, h: h}
	p.mu.Lock()
	p.trays = append(p.trays, t)
	p.mu.Unlock()
	return t, nil
}

func (p *scriptedPlatform) TrayAvailable() bool { return true }

func (p *scriptedPlatform) NewTrayPanel(_ platform.Tray, opts platform.TrayPanelOptions, h platform.Handler) (platform.TrayPanel, error) {
	id := p.nextTarget.Add(1)
	w := &scriptedWindow{
		plat:   p,
		h:      h,
		width:  opts.Width,
		height: opts.Height,
		hidden: true,
		target: platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: id},
	}
	return &scriptedTrayPanel{scriptedWindow: w}, nil
}

type scriptedTray struct {
	plat   *scriptedPlatform
	spec   platform.TraySpec
	h      platform.TrayHandler
	closed bool
}

func (t *scriptedTray) Update(spec platform.TraySpec) { t.spec = spec }
func (t *scriptedTray) Close()                        { t.closed = true }

type scriptedTrayPanel struct {
	*scriptedWindow
	shown bool
}

func (tp *scriptedTrayPanel) ShowAtTray(*platform.TrayAnchor) { tp.shown = true; tp.hidden = false }
func (tp *scriptedTrayPanel) HidePanel()                      { tp.shown = false; tp.hidden = true }
func (tp *scriptedTrayPanel) SetContentSize(w, h float32)     { tp.width, tp.height = w, h }

type scriptedWindow struct {
	plat   *scriptedPlatform
	h      platform.Handler
	title  string
	width  float32
	height float32
	hidden bool
	closed atomic.Bool
	target platform.SurfaceTarget
	frameQ atomic.Bool
}

func (w *scriptedWindow) Target() platform.SurfaceTarget { return w.target }
func (w *scriptedWindow) Size() (float32, float32, float32) {
	if w.width <= 0 {
		w.width = 320
	}
	if w.height <= 0 {
		w.height = 240
	}
	return w.width, w.height, 1
}
func (w *scriptedWindow) SetTitle(title string) { w.title = title }
func (w *scriptedWindow) RequestFrame() {
	if w.closed.Load() {
		return
	}
	if w.frameQ.CompareAndSwap(false, true) {
		w.plat.Post(func() {
			w.frameQ.Store(false)
			if !w.closed.Load() && w.h != nil {
				w.h.Frame(platform.FrameInfo{})
			}
		})
	}
}
func (w *scriptedWindow) SetCursor(platform.Cursor)              {}
func (w *scriptedWindow) SetTextInput(*platform.TextInput)       {}
func (w *scriptedWindow) CommitsCompositionOnBlur() bool         { return false }
func (w *scriptedWindow) SetKeyCapture(bool)                     {}
func (w *scriptedWindow) PublishesAccessibility() bool           { return false }
func (w *scriptedWindow) SetAccessibility(*platform.AXNode)      {}
func (w *scriptedWindow) SyncHosts([]platform.HostSpec)          {}
func (w *scriptedWindow) HostCommand(string, any) error          { return nil }
func (w *scriptedWindow) HostSnapshot(string) platform.HostImage { return platform.HostImage{} }
func (w *scriptedWindow) Activate()                              { w.hidden = false }
func (w *scriptedWindow) Hide()                                  { w.hidden = true }
func (w *scriptedWindow) Minimize()                              {}
func (w *scriptedWindow) ToggleMaximize()                        {}
func (w *scriptedWindow) RequiresInlinePresentation() bool {
	return w.plat != nil && w.plat.requireInline
}
func (w *scriptedWindow) Close() {
	if w.closed.CompareAndSwap(false, true) && w.h != nil {
		w.h.Closed()
	}
}

type scriptedGPUBackend struct {
	mu                 sync.Mutex
	newSurfaceFn       func(t platform.SurfaceTarget, opts gpuOpenOptions, call int) (gpuSurface, error)
	openCalls          int
	resets             int
	optsHistory        []gpuOpenOptions
	curOpts            gpuOpenOptions
	isFailed           bool
	allowSWFallback    bool
	usingSW            bool
	abandonedOverLimit bool
}

func (b *scriptedGPUBackend) newSurface(t platform.SurfaceTarget) (gpuSurface, error) {
	b.mu.Lock()
	b.openCalls++
	call := b.openCalls
	opts := b.curOpts
	fn := b.newSurfaceFn
	b.mu.Unlock()
	if fn != nil {
		return fn(t, opts, call)
	}
	return &scriptedSurface{}, nil
}

func (b *scriptedGPUBackend) failed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.isFailed
}

func (b *scriptedGPUBackend) reset() {
	b.mu.Lock()
	b.resets++
	b.isFailed = false
	b.mu.Unlock()
}

func (b *scriptedGPUBackend) setOpenOptions(opts gpuOpenOptions) {
	b.mu.Lock()
	b.curOpts = opts
	b.optsHistory = append(b.optsHistory, opts)
	if opts.ForceSoftware {
		b.usingSW = true
	}
	b.mu.Unlock()
}

func (b *scriptedGPUBackend) canFallbackSoftware() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.allowSWFallback && !b.usingSW
}

func (b *scriptedGPUBackend) usingSoftware() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.usingSW
}

func (b *scriptedGPUBackend) abandonedOverflow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.abandonedOverLimit
}

type scriptedSurface struct {
	mu        sync.Mutex
	configErr error
	renderFn  func() error
	closed    bool
	abandoned bool
	renders   int
}

func (s *scriptedSurface) Configure(int, int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.configErr
}

func (s *scriptedSurface) Render(*scene.Scene, scene.GlyphRasterizer) error {
	s.mu.Lock()
	s.renders++
	fn := s.renderFn
	s.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return nil
}

func (s *scriptedSurface) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

func (s *scriptedSurface) Abandoned() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.abandoned
}

func testFonts(t *testing.T) *text.FontSystem {
	t.Helper()
	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return fonts
}

func TestGPUErrorStagesAndErrNoRendererCompat(t *testing.T) {
	stages := []struct {
		stage GPUStage
		name  string
	}{
		{GPUStageLibrary, "library"},
		{GPUStageAdapter, "adapter"},
		{GPUStageDevice, "device"},
		{GPUStageSurface, "surface"},
		{GPUStageDeviceLost, "device-lost"},
	}
	for _, tc := range stages {
		if got := tc.stage.String(); got != tc.name {
			t.Errorf("stage %d String() = %q, want %q", tc.stage, got, tc.name)
		}
		cause := errors.New("root cause")
		err := &GPUError{Stage: tc.stage, Err: cause}
		if !errors.Is(err, ErrNoRenderer) {
			t.Errorf("stage %s: errors.Is(err, ErrNoRenderer) = false", tc.name)
		}
		if !errors.Is(err, cause) {
			t.Errorf("stage %s: Unwrap lost root cause", tc.name)
		}
		var ge *GPUError
		if !errors.As(err, &ge) || ge.Stage != tc.stage {
			t.Errorf("stage %s: errors.As failed", tc.name)
		}
	}

	// Verify Screenshot / renderOffscreen preserves inner *GPUError and ErrNoRenderer.
	t.Setenv("AMBI_WGPU_LIB", "/nonexistent/wgpu/library/path")
	h := NewHeadless(newView(func(*Cx) Element { return Div().Size(32) }), HeadlessOptions{Width: 64, Height: 64})
	defer h.Close()
	_, err := h.Screenshot()
	if err == nil {
		t.Fatal("Screenshot with nonexistent AMBI_WGPU_LIB succeeded")
	}
	if !errors.Is(err, ErrNoRenderer) {
		t.Fatalf("Screenshot err = %v, want errors.Is(ErrNoRenderer)", err)
	}
	var ge *GPUError
	if !errors.As(err, &ge) || ge.Stage != GPUStageLibrary {
		t.Fatalf("Screenshot err = %v, want errors.As(*GPUError{Stage: GPUStageLibrary})", err)
	}
}

func TestGPUStartupFailureAllStagesAndDialogPolicy(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		mode := "inline"
		if threaded {
			mode = "threaded"
		}
		t.Run(mode, func(t *testing.T) {
			for _, tc := range []struct {
				name      string
				webStage  webgpu.Stage
				wantStage GPUStage
			}{
				{"library", webgpu.StageLibrary, GPUStageLibrary},
				{"adapter", webgpu.StageAdapter, GPUStageAdapter},
				{"device", webgpu.StageDevice, GPUStageDevice},
				{"surface", webgpu.StageSurface, GPUStageSurface},
			} {
				t.Run(tc.name, func(t *testing.T) {
					// Ensure AMBI_GPU_ERROR_DIALOG is not disabled so default dialog triggers on mock platform.
					enableFatalDialogInTest(t)
					t.Setenv(gpuErrorDialogEnv, "")
					plat := newScriptedPlatform()
					longDetail := strings.Repeat("x", 700)
					gpu := &scriptedGPUBackend{
						newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
							return nil, webgpu.WrapStage(tc.webStage, errors.New("boom: "+longDetail))
						},
					}
					var reported []error
					err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, threaded, nil, nil, nil, func(app *App) {
						app.OnError(func(e error) { reported = append(reported, e) })
						app.OpenWindow(WindowOptions{Title: "MyApp Window", Width: 300, Height: 200}, newView(func(*Cx) Element { return Div() }))
					})
					var ge *GPUError
					if !errors.As(err, &ge) || ge.Stage != tc.wantStage {
						t.Fatalf("Run returned %v, want *GPUError{Stage: %s}", err, tc.wantStage)
					}
					if !errors.Is(err, ErrNoRenderer) {
						t.Fatalf("Run error %v does not match ErrNoRenderer", err)
					}
					if len(reported) == 0 {
						t.Fatal("OnError did not receive startup GPUError")
					}
					dialogs := plat.dialogCalls()
					if len(dialogs) != 1 {
						t.Fatalf("dialog calls = %d, want 1", len(dialogs))
					}
					if dialogs[0].title != "MyApp Window" {
						t.Errorf("dialog title = %q, want MyApp Window", dialogs[0].title)
					}
					if !strings.Contains(dialogs[0].message, "The graphics device could not be started.") ||
						!strings.Contains(dialogs[0].message, "Stage: "+tc.wantStage.String()) ||
						!strings.Contains(dialogs[0].message, "AMBI_GPU_INFO=1") ||
						!strings.Contains(dialogs[0].message, "...") {
						t.Errorf("unexpected dialog body:\n%s", dialogs[0].message)
					}
					for _, w := range plat.windows {
						if !w.closed.Load() {
							t.Fatal("window remained open after startup GPU failure")
						}
					}
				})
			}

			t.Run("SetGPUErrorDialog_false_suppresses_dialog", func(t *testing.T) {
				t.Setenv(gpuErrorDialogEnv, "")
				plat := newScriptedPlatform()
				gpu := &scriptedGPUBackend{
					newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
						return nil, webgpu.WrapStage(webgpu.StageLibrary, errors.New("missing lib"))
					},
				}
				var reported []error
				err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, threaded, nil, nil, nil, func(app *App) {
					app.OpenWindow(WindowOptions{Title: "App", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
					// Set after OpenWindow to verify deferred/async receipt respects late setup calls.
					app.OnError(func(e error) { reported = append(reported, e) })
					app.SetGPUErrorDialog(false)
				})
				var ge *GPUError
				if !errors.As(err, &ge) || ge.Stage != GPUStageLibrary {
					t.Fatalf("Run = %v, want GPUStageLibrary", err)
				}
				if len(reported) == 0 {
					t.Fatal("OnError must still run when dialog is disabled")
				}
				if len(plat.dialogCalls()) != 0 {
					t.Fatalf("dialog should be suppressed by SetGPUErrorDialog(false), got %v", plat.dialogCalls())
				}
			})

			t.Run("env_AMBI_GPU_ERROR_DIALOG_0_suppresses_dialog", func(t *testing.T) {
				t.Setenv(gpuErrorDialogEnv, "0")
				plat := newScriptedPlatform()
				gpu := &scriptedGPUBackend{
					newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
						return nil, webgpu.WrapStage(webgpu.StageAdapter, webgpu.ErrNoAdapter)
					},
				}
				err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, threaded, nil, nil, nil, func(app *App) {
					app.SetGPUErrorDialog(true)
					app.OpenWindow(WindowOptions{Title: "App", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
				})
				var ge *GPUError
				if !errors.As(err, &ge) || ge.Stage != GPUStageAdapter {
					t.Fatalf("Run = %v, want GPUStageAdapter", err)
				}
				if len(plat.dialogCalls()) != 0 {
					t.Fatalf("dialog should be suppressed by AMBI_GPU_ERROR_DIALOG=0")
				}
			})
		})
	}
}

func TestGPUBootstrappingBoundariesD3326(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		mode := "inline"
		if threaded {
			mode = "threaded"
		}
		t.Run(mode, func(t *testing.T) {
			t.Run("hidden_only_window_skips_blocking_dialog", func(t *testing.T) {
				t.Setenv(gpuErrorDialogEnv, "")
				plat := newScriptedPlatform()
				gpu := &scriptedGPUBackend{
					newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
						return nil, webgpu.WrapStage(webgpu.StageDevice, errors.New("device failed"))
					},
				}
				var reported int
				err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, threaded, nil, nil, nil, func(app *App) {
					app.OnError(func(error) { reported++ })
					app.OpenWindow(WindowOptions{Title: "Bg", Width: 200, Height: 120, Hidden: true}, newView(func(*Cx) Element { return Div() }))
				})
				var ge *GPUError
				if !errors.As(err, &ge) || ge.Stage != GPUStageDevice {
					t.Fatalf("Run = %v, want GPUStageDevice", err)
				}
				if reported == 0 {
					t.Fatal("OnError did not run for hidden-only window startup failure")
				}
				if len(plat.dialogCalls()) != 0 {
					t.Fatalf("hidden-only app must skip blocking dialog (D3326 Q3=B), got %v", plat.dialogCalls())
				}
			})

			t.Run("parallel_multi_window_partial_surface_failure_does_not_kill_healthy_sibling", func(t *testing.T) {
				t.Setenv(gpuErrorDialogEnv, "")
				plat := newScriptedPlatform()
				healthyPresented := make(chan struct{}, 1)
				gpu := &scriptedGPUBackend{
					newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
						if target.MetalLayer == 1 {
							return nil, webgpu.WrapStage(webgpu.StageSurface, errors.New("window 1 surface broken"))
						}
						return &scriptedSurface{
							renderFn: func() error {
								select {
								case healthyPresented <- struct{}{}:
								default:
								}
								return nil
							},
						}, nil
					},
				}
				var reported []error
				var appRef *App
				err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, threaded, nil, nil, nil, func(app *App) {
					appRef = app
					app.OnError(func(e error) { reported = append(reported, e) })
					app.OpenWindow(WindowOptions{Title: "Bad", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
					app.OpenWindow(WindowOptions{Title: "Good", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
					go func() {
						select {
						case <-healthyPresented:
							app.Post(func() { app.Quit() })
						case <-time.After(2 * time.Second):
							app.Post(func() { app.Quit() })
						}
					}()
				})
				if err != nil {
					t.Fatalf("partial Surface failure killed healthy sibling: Run returned %v", err)
				}
				if len(plat.dialogCalls()) != 0 {
					t.Fatalf("partial Surface failure must not show fatal dialog: %v", plat.dialogCalls())
				}
				if len(reported) == 0 {
					t.Fatal("expected OnError to record window 1 Surface error")
				}
				_ = appRef
			})

			t.Run("parallel_multi_window_all_surface_failures_trigger_fatal_exit", func(t *testing.T) {
				enableFatalDialogInTest(t)
				t.Setenv(gpuErrorDialogEnv, "")
				plat := newScriptedPlatform()
				gpu := &scriptedGPUBackend{
					newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
						return nil, webgpu.WrapStage(webgpu.StageSurface, errors.New("surface broken"))
					},
				}
				err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, threaded, nil, nil, nil, func(app *App) {
					app.OpenWindow(WindowOptions{Title: "W1", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
					app.OpenWindow(WindowOptions{Title: "W2", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
				})
				var ge *GPUError
				if !errors.As(err, &ge) || ge.Stage != GPUStageSurface {
					t.Fatalf("Run = %v, want GPUStageSurface", err)
				}
				if len(plat.dialogCalls()) != 1 {
					t.Fatalf("dialog calls = %d, want 1", len(plat.dialogCalls()))
				}
			})

			t.Run("tray_only_first_window_lazy_gpu_and_bootstrap_failure", func(t *testing.T) {
				enableFatalDialogInTest(t)
				t.Setenv(gpuErrorDialogEnv, "")
				plat := newScriptedPlatform()
				gpu := &scriptedGPUBackend{
					newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
						return nil, webgpu.WrapStage(webgpu.StageDevice, errors.New("tray gpu failed"))
					},
				}
				var openCallsAtSetup int
				var reported []error
				err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, threaded, nil, nil, nil, func(app *App) {
					app.SetQuitOnLastWindowClosed(false)
					app.OnError(func(e error) { reported = append(reported, e) })
					tray, trayErr := app.NewTray(TrayOptions{
						Icon:    image.NewRGBA(image.Rect(0, 0, 16, 16)),
						Tooltip: "TrayApp",
						Panel: &TrayPanelOptions{
							Width:  280,
							Height: 200,
							Root:   newView(func(*Cx) Element { return Div() }),
						},
					})
					if trayErr != nil {
						t.Errorf("NewTray: %v", trayErr)
						app.Quit()
						return
					}
					gpu.mu.Lock()
					openCallsAtSetup = gpu.openCalls
					gpu.mu.Unlock()
					// Open the tray panel asynchronously as the very first GPU surface.
					app.Post(func() {
						tray.OpenPanel()
					})
				})
				if openCallsAtSetup != 0 {
					t.Fatalf("windowless tray app opened GPU during setup (calls=%d), violating D3326 Q3=B", openCallsAtSetup)
				}
				var ge *GPUError
				if !errors.As(err, &ge) || ge.Stage != GPUStageDevice {
					t.Fatalf("tray-first GPU failure Run = %v, want GPUStageDevice", err)
				}
				if len(reported) == 0 {
					t.Fatal("OnError did not receive tray-first GPU failure")
				}
				if len(plat.dialogCalls()) != 1 {
					t.Fatalf("tray-first open panel should show 1 fatal dialog, got %d", len(plat.dialogCalls()))
				}
			})
		})
	}
}

func TestGPURecoveryWindowSurfaceRetriesDedupAndEscalation(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")

	t.Run("frame_represent_surface_error_recovers_within_4_retries_and_resets_counter", func(t *testing.T) {
		plat := newScriptedPlatform()
		var renderCount atomic.Int32
		var createCount atomic.Int32
		recoveredCh := make(chan struct{}, 1)
		gpu := &scriptedGPUBackend{
			newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
				n := createCount.Add(1)
				return &scriptedSurface{
					renderFn: func() error {
						rc := renderCount.Add(1)
						if n == 1 && rc == 2 {
							// 2nd render (triggered via platformHandler.Frame ContentLost) fails with healthy device.
							return webgpu.WrapStage(webgpu.StageSurface, errors.New("swapchain outdated"))
						}
						if n == 2 {
							select {
							case recoveredCh <- struct{}{}:
							default:
							}
						}
						return nil
					},
				}, nil
			},
		}

		var wHandle *Window
		var appRef *App
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
			appRef = app
			app.OnError(func(error) {})
			wHandle = app.OpenWindow(WindowOptions{Title: "Retry", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			// Trigger ContentLost re-present on platformHandler.Frame after initial render.
			app.Post(func() {
				if len(plat.windows) > 0 {
					plat.windows[0].h.Frame(platform.FrameInfo{ContentLost: true})
				}
			})
			go func() {
				select {
				case <-recoveredCh:
					app.Post(func() {
						// Inject a stale-generation error receipt: must be ignored.
						wHandle.rt.handleRenderError(renderReceipt{
							window:      wHandle.rt,
							surfaceGen:  1, // stale (recreated is >= 2)
							deviceEpoch: app.deviceEpoch,
							outcome:     renderFailed,
							err:         webgpu.WrapStage(webgpu.StageSurface, errors.New("stale receipt")),
						})
						app.Quit()
					})
				case <-time.After(3 * time.Second):
					app.Post(func() { app.Quit() })
				}
			}()
		})
		if err != nil {
			t.Fatalf("expected surface retry recovery to succeed, got %v", err)
		}
		if got := createCount.Load(); got != 2 {
			t.Fatalf("surface creations = %d, want 2 (initial + 1 window-level recreate)", got)
		}
		gpu.mu.Lock()
		resets := gpu.resets
		gpu.mu.Unlock()
		// Only 1 reset from normal shutdown; 0 device-level recoveries!
		if resets != 1 {
			t.Fatalf("device resets = %d, want 1 (shutdown only, no recoverGPU escalation)", resets)
		}
		if wHandle.rt.surfaceRetries != 0 {
			t.Fatalf("surfaceRetries = %d after successful present + stale receipt, want 0", wHandle.rt.surfaceRetries)
		}
		_ = appRef
	})

	t.Run("four_window_surface_retries_exhausted_escalates_to_recoverGPU", func(t *testing.T) {
		plat := newScriptedPlatform()
		var deviceRecovered atomic.Bool
		var createCalls atomic.Int32
		doneCh := make(chan struct{}, 1)
		gpu := &scriptedGPUBackend{
			newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
				c := createCalls.Add(1)
				if c == 1 {
					return &scriptedSurface{
						renderFn: func() error {
							return webgpu.WrapStage(webgpu.StageSurface, errors.New("surface broken"))
						},
					}, nil
				}
				// Next 4 window-level recreate attempts fail while device is healthy.
				if c <= 5 {
					return nil, webgpu.WrapStage(webgpu.StageSurface, errors.New("still broken"))
				}
				// 6th call happens after escalation to recoverGPU!
				deviceRecovered.Store(true)
				return &scriptedSurface{
					renderFn: func() error {
						select {
						case doneCh <- struct{}{}:
						default:
						}
						return nil
					},
				}, nil
			},
		}

		// Use ManualClock via an injected clock so the 100+250+500+1000ms backoff
		// runs deterministically without sleeping ~2s.
		var wRT *windowRuntime
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			now := time.Unix(1000, 0)
			app.clock = &now
			w := app.OpenWindow(WindowOptions{Title: "Escalate", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			wRT = w.rt
			go func() {
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					select {
					case <-doneCh:
						app.Post(func() { app.Quit() })
						return
					default:
					}
					app.Post(func() {
						if len(app.timers) > 0 {
							now = now.Add(1100 * time.Millisecond)
							app.runTimers()
						}
					})
					time.Sleep(5 * time.Millisecond)
				}
				app.Post(func() { app.Quit() })
			}()
		})
		if err != nil {
			t.Fatalf("Run returned %v, want nil after escalation recovery", err)
		}
		if !deviceRecovered.Load() {
			t.Fatalf("did not escalate to recoverGPU after 4 window retries (createCalls=%d, retries=%d)", createCalls.Load(), wRT.surfaceRetries)
		}
		gpu.mu.Lock()
		resets := gpu.resets
		gpu.mu.Unlock()
		// 1 reset from recoverGPU escalation + 1 reset from normal shutdown.
		if resets < 2 {
			t.Fatalf("resets = %d, want >= 2 (1 escalation recoverGPU + 1 shutdown)", resets)
		}
	})
}

func TestGPUAbandonedQuotaOverflowEscalatesUnderWebGPUTestStrict(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")

	var devicesMu sync.Mutex
	var devices []*webgputest.Device
	var currentDev *webgputest.Device
	var ctx *gpu.Context
	var resets atomic.Int32
	recoveredCh := make(chan struct{}, 1)

	backend := &webgputestQuotaBackend{
		newDev: func() *webgputest.Device {
			d := webgputest.New()
			d.Strict = true
			devicesMu.Lock()
			devices = append(devices, d)
			currentDev = d
			// First device fails Present on every frame so surfaces become abandoned.
			// Second device (created after recoverGPU) presents cleanly.
			if len(devices) == 1 {
				d.PresentStatus = webgpu.SurfaceStatusError
			}
			devicesMu.Unlock()
			return d
		},
		onReset: func() { resets.Add(1) },
		onRenderSuccess: func() {
			if resets.Load() >= 1 {
				select {
				case recoveredCh <- struct{}{}:
				default:
				}
			}
		},
	}
	_ = currentDev
	_ = ctx

	plat := newScriptedPlatform()
	err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
		app.OnError(func(error) {})
		now := time.Unix(2000, 0)
		app.clock = &now
		app.OpenWindow(WindowOptions{Title: "Quota", Width: 160, Height: 120}, newView(func(*Cx) Element { return Div().Size(80) }))
		go func() {
			deadline := time.Now().Add(4 * time.Second)
			for time.Now().Before(deadline) {
				select {
				case <-recoveredCh:
					app.Post(func() { app.Quit() })
					return
				default:
				}
				app.Post(func() {
					// Pre-seed abandoned count up to MaxAbandonedSurfaces so the
					// next abandoned surface crosses cap+1 (9) and escalates.
					if len(app.timers) > 0 {
						now = now.Add(1100 * time.Millisecond)
						app.runTimers()
					}
				})
				time.Sleep(5 * time.Millisecond)
			}
			app.Post(func() { app.Quit() })
		}()
	})
	if err != nil {
		t.Fatalf("Run returned %v, want nil after abandoned-quota escalation recovery", err)
	}
	if resets.Load() < 2 {
		t.Fatalf("resets = %d, want >= 2 (abandoned overflow recoverGPU + shutdown)", resets.Load())
	}
	devicesMu.Lock()
	defer devicesMu.Unlock()
	if len(devices) < 2 {
		t.Fatalf("devices created = %d, want >= 2", len(devices))
	}
	for i, d := range devices {
		if len(d.Violations) != 0 {
			t.Fatalf("device %d had webgputest Strict violations: %v", i, d.Violations)
		}
	}
}

type webgputestQuotaBackend struct {
	mu              sync.Mutex
	quota           *gpu.AbandonedQuota
	newDev          func() *webgputest.Device
	onReset         func()
	onRenderSuccess func()
	ctx             *gpu.Context
	dev             *webgputest.Device
}

func (b *webgputestQuotaBackend) ensureQuota() *gpu.AbandonedQuota {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.quota == nil {
		b.quota = gpu.NewAbandonedQuota()
	}
	return b.quota
}

func (b *webgputestQuotaBackend) newSurface(t platform.SurfaceTarget) (gpuSurface, error) {
	if b.ctx == nil {
		b.dev = b.newDev()
		ctx, err := gpu.NewContextWithQuota(b.dev, b.ensureQuota())
		if err != nil {
			return nil, err
		}
		b.ctx = ctx
		// Pre-abandon MaxAbandonedSurfaces-1 handles so the test verifies cap
		// (8: still window-level recreate) and cap+1 (9: escalates to recoverGPU)
		// quickly without waiting through 9 timer rounds.
		if b.dev.PresentStatus == webgpu.SurfaceStatusError {
			for range gpu.MaxAbandonedSurfaces - 1 {
				s, err := b.ctx.NewSurface(t)
				if err != nil {
					return nil, err
				}
				if err := s.Configure(32, 32); err != nil {
					return nil, err
				}
				var sc scene.Scene
				sc.Reset(32, 32, scene.Color{A: 1})
				_ = s.Render(&sc, nil)
				s.Close()
			}
		}
	}
	s, err := b.ctx.NewSurface(t)
	if err != nil {
		return nil, err
	}
	return &quotaTestSurface{s: s, onSuccess: b.onRenderSuccess}, nil
}

func (b *webgputestQuotaBackend) failed() bool                  { return b.ctx != nil && b.ctx.DeviceError() != nil }
func (b *webgputestQuotaBackend) setOpenOptions(gpuOpenOptions) {}
func (b *webgputestQuotaBackend) canFallbackSoftware() bool     { return false }
func (b *webgputestQuotaBackend) usingSoftware() bool           { return false }
func (b *webgputestQuotaBackend) abandonedOverflow() bool       { return b.ensureQuota().Overflow() }
func (b *webgputestQuotaBackend) abandonedExhausted() bool      { return b.ensureQuota().Exhausted() }
func (b *webgputestQuotaBackend) reset() {
	if b.onReset != nil {
		b.onReset()
	}
	if b.ctx != nil {
		b.ctx.Close()
		b.ctx = nil
	}
}

type quotaTestSurface struct {
	s         *gpu.Surface
	onSuccess func()
}

func (q *quotaTestSurface) Configure(w, h int) error {
	return surfaceRenderError(q.s.Configure(w, h))
}
func (q *quotaTestSurface) Render(sc *scene.Scene, r scene.GlyphRasterizer) error {
	err := surfaceRenderError(q.s.Render(sc, r))
	if err == nil && q.onSuccess != nil {
		q.onSuccess()
	}
	return err
}
func (q *quotaTestSurface) Abandon() { q.s.Abandon() }
func (q *quotaTestSurface) Close()   { q.s.Close() }

func TestGPUDeviceRecoverySoftwareFallbackAndFatalExit(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		mode := "inline"
		if threaded {
			mode = "threaded"
		}
		t.Run(mode, func(t *testing.T) {
			t.Run("software_fallback_succeeds_after_3_hardware_failures", func(t *testing.T) {
				t.Setenv(gpuErrorDialogEnv, "0")
				plat := newScriptedPlatform()
				swPresented := make(chan struct{}, 1)
				var gpu *scriptedGPUBackend
				gpu = &scriptedGPUBackend{
					allowSWFallback: true,
					newSurfaceFn: func(_ platform.SurfaceTarget, opts gpuOpenOptions, _ int) (gpuSurface, error) {
						if opts.ForceSoftware {
							return &scriptedSurface{
								renderFn: func() error {
									select {
									case swPresented <- struct{}{}:
									default:
									}
									return nil
								},
							}, nil
						}
						return &scriptedSurface{
							renderFn: func() error {
								gpu.mu.Lock()
								gpu.isFailed = true
								gpu.mu.Unlock()
								return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("hardware lost"))
							},
						}, nil
					},
				}

				err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, threaded, nil, nil, nil, func(app *App) {
					app.OnError(func(error) {})
					app.OpenWindow(WindowOptions{Title: "Fallback", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
					go func() {
						select {
						case <-swPresented:
							app.Post(func() { app.Quit() })
						case <-time.After(3 * time.Second):
							app.Post(func() { app.Quit() })
						}
					}()
				})
				if err != nil {
					t.Fatalf("Run = %v, want nil after software fallback succeeded", err)
				}
				gpu.mu.Lock()
				history := append([]gpuOpenOptions(nil), gpu.optsHistory...)
				gpu.mu.Unlock()
				if len(history) != 4 {
					t.Fatalf("open options history = %+v, want 3 hardware-only + 1 ForceSoftware", history)
				}
				for i := range 3 {
					if !history[i].ExcludeSoftware || history[i].ForceSoftware {
						t.Errorf("attempt %d opts = %+v, want ExcludeSoftware=true", i+1, history[i])
					}
				}
				if !history[3].ForceSoftware {
					t.Errorf("attempt 4 opts = %+v, want ForceSoftware=true", history[3])
				}
			})

			t.Run("software_fallback_also_fails_triggers_fatal_DeviceLost_and_closes_windows", func(t *testing.T) {
				enableFatalDialogInTest(t)
				t.Setenv(gpuErrorDialogEnv, "")
				plat := newScriptedPlatform()
				var gpu *scriptedGPUBackend
				gpu = &scriptedGPUBackend{
					allowSWFallback: true,
					newSurfaceFn: func(_ platform.SurfaceTarget, opts gpuOpenOptions, _ int) (gpuSurface, error) {
						return &scriptedSurface{
							renderFn: func() error {
								gpu.mu.Lock()
								gpu.isFailed = true
								gpu.mu.Unlock()
								return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("device lost"))
							},
						}, nil
					},
				}
				err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, threaded, nil, nil, nil, func(app *App) {
					app.OnError(func(error) {})
					app.OpenWindow(WindowOptions{Title: "Doomed", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
				})
				var ge *GPUError
				if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
					t.Fatalf("Run = %v, want GPUStageDeviceLost", err)
				}
				dialogs := plat.dialogCalls()
				if len(dialogs) != 1 || !strings.Contains(dialogs[0].message, "The graphics device was lost") {
					t.Fatalf("unexpected fatal dialog: %+v", dialogs)
				}
				for _, w := range plat.windows {
					if !w.closed.Load() {
						t.Fatal("window was not closed on fatal DeviceLost")
					}
				}
			})

			t.Run("total_recovery_duration_budget_caps_slow_repeated_losses", func(t *testing.T) {
				t.Setenv(gpuErrorDialogEnv, "0")
				plat := newScriptedPlatform()
				var gpu *scriptedGPUBackend
				now := time.Unix(5000, 0)
				gpu = &scriptedGPUBackend{
					allowSWFallback: false,
					newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
						return &scriptedSurface{
							renderFn: func() error {
								gpu.mu.Lock()
								gpu.isFailed = true
								gpu.mu.Unlock()
								return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("intermittent loss"))
							},
						}, nil
					},
				}
				err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, threaded, nil, nil, nil, func(app *App) {
					// Advance manual clock on the UI thread inside OnError so the 2s
					// rate-limit window forgives gpuRecoveries back to 1, yet the 10s
					// total recovery duration budget still terminates recovery.
					app.OnError(func(error) {
						now = now.Add(4 * time.Second)
					})
					app.clock = &now
					app.OpenWindow(WindowOptions{Title: "SlowLoss", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
				})
				var ge *GPUError
				if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
					t.Fatalf("Run = %v, want GPUStageDeviceLost when total recovery duration exceeded", err)
				}
			})
		})
	}
}

func TestGPUFrameRePresentFailureThreadedAndInitialSoftwarePolicy(t *testing.T) {
	t.Run("threaded_frame_represent_surface_error_recovers_without_device_reset", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		plat := newScriptedPlatform()
		var renderCount atomic.Int32
		var createCount atomic.Int32
		firstRenderDone := make(chan struct{}, 1)
		recoveredCh := make(chan struct{}, 1)
		gpu := &scriptedGPUBackend{
			newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
				n := createCount.Add(1)
				return &scriptedSurface{
					renderFn: func() error {
						rc := renderCount.Add(1)
						if n == 1 && rc == 1 {
							select {
							case firstRenderDone <- struct{}{}:
							default:
							}
							return nil
						}
						if n == 1 && rc == 2 {
							return webgpu.WrapStage(webgpu.StageSurface, errors.New("swapchain outdated on re-present"))
						}
						if n == 2 {
							select {
							case recoveredCh <- struct{}{}:
							default:
							}
						}
						return nil
					},
				}, nil
			},
		}

		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			app.OpenWindow(WindowOptions{Title: "ThreadedRePresent", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			go func() {
				select {
				case <-firstRenderDone:
					app.Post(func() {
						if len(plat.windows) > 0 {
							plat.windows[0].h.Frame(platform.FrameInfo{ContentLost: true})
						}
					})
				case <-time.After(3 * time.Second):
					app.Post(func() { app.Quit() })
					return
				}
				select {
				case <-recoveredCh:
					app.Post(func() { app.Quit() })
				case <-time.After(3 * time.Second):
					app.Post(func() { app.Quit() })
				}
			}()
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if got := createCount.Load(); got != 2 {
			t.Fatalf("surface creations = %d, want 2 (initial + 1 window recreate)", got)
		}
		gpu.mu.Lock()
		resets := gpu.resets
		gpu.mu.Unlock()
		if resets != 1 {
			t.Fatalf("resets = %d, want 1 (shutdown only)", resets)
		}
	})

	t.Run("initial_software_adapter_skips_redundant_software_fallback_attempt", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		plat := newScriptedPlatform()
		var gpu *scriptedGPUBackend
		gpu = &scriptedGPUBackend{
			allowSWFallback: true,
			usingSW:         true,
			newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
				return &scriptedSurface{
					renderFn: func() error {
						gpu.mu.Lock()
						gpu.isFailed = true
						gpu.mu.Unlock()
						return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("software device lost"))
					},
				}, nil
			},
		}
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			app.OpenWindow(WindowOptions{Title: "InitialSW", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
		})
		var ge *GPUError
		if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
			t.Fatalf("Run = %v, want GPUStageDeviceLost", err)
		}
		gpu.mu.Lock()
		history := append([]gpuOpenOptions(nil), gpu.optsHistory...)
		gpu.mu.Unlock()
		if len(history) != 3 {
			t.Fatalf("open options history = %+v, want exactly 3 recovery attempts (no 4th ForceSoftware retry)", history)
		}
		for i, opt := range history {
			if opt.ForceSoftware {
				t.Errorf("attempt %d unexpectedly set ForceSoftware=true when already using software", i+1)
			}
		}
	})

	t.Run("stale_generation_device_failed_receipt_is_not_dropped", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		var resets atomic.Int32
		gpu := &scriptedGPUBackend{
			newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
				return &scriptedSurface{}, nil
			},
		}
		h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{Width: 160, Height: 120})
		defer h.Close()
		h.app.gpu = gpu
		h.app.OnError(func(error) {})
		w := h.w
		w.surface = &scriptedSurface{}
		w.surfaceState = surfaceReady
		h.app.gpuState = gpuStateReady
		prevGen := w.presented.gen
		w.presented.gen = prevGen + 1 // simulate a newer logical frame already committed
		w.applyRenderReceipt(renderReceipt{
			window:      w,
			generation:  prevGen, // stale generation
			deviceEpoch: h.app.deviceEpoch,
			outcome:     renderFailed,
			flags:       receiptDeviceFailed,
			err:         webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("lost during older frame")),
		}, false)
		gpu.mu.Lock()
		resets.Store(int32(gpu.resets))
		gpu.mu.Unlock()
		if resets.Load() != 1 {
			t.Fatalf("resets = %d, want 1 (stale-generation deviceFailed receipt must trigger recoverGPU)", resets.Load())
		}
	})
}

type capBoundaryBackend struct {
	mu             sync.Mutex
	quota          *gpu.AbandonedQuota
	ctx            *gpu.Context
	devices        []*webgputest.Device
	resets         atomic.Int32
	allowSW        bool
	swOptsSeen     atomic.Bool
	presentStatus  webgpu.SurfaceStatus
	failUntilReset bool
	blockNewSurf   bool
	enterCreate    chan struct{}
	unblockCreate  chan struct{}
	wrapDevice     func(*webgputest.Device) webgpu.Device
}

func (b *capBoundaryBackend) ensureQuota() *gpu.AbandonedQuota {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.quota == nil {
		b.quota = gpu.NewAbandonedQuota()
	}
	return b.quota
}

func (b *capBoundaryBackend) newSurface(t platform.SurfaceTarget) (gpuSurface, error) {
	b.mu.Lock()
	block := b.blockNewSurf
	enter := b.enterCreate
	unblock := b.unblockCreate
	if block {
		b.blockNewSurf = false
	}
	b.mu.Unlock()
	if block {
		close(enter)
		<-unblock
	}

	b.mu.Lock()
	if b.ctx == nil {
		d := webgputest.New()
		d.Strict = true
		if b.presentStatus != 0 && (!b.failUntilReset || len(b.devices) == 0) {
			d.PresentStatus = b.presentStatus
		}
		var wdev webgpu.Device = d
		if b.wrapDevice != nil {
			wdev = b.wrapDevice(d)
		}
		ctx, err := gpu.NewContextWithQuota(wdev, b.quota)
		if err != nil {
			b.mu.Unlock()
			return nil, err
		}
		b.ctx = ctx
		b.devices = append(b.devices, d)
	}
	ctx := b.ctx
	b.mu.Unlock()
	s, err := ctx.NewSurface(t)
	if err != nil {
		return nil, err
	}
	return &quotaTestSurface{s: s}, nil
}

func (b *capBoundaryBackend) failed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ctx != nil && b.ctx.DeviceError() != nil
}
func (b *capBoundaryBackend) setOpenOptions(opts gpuOpenOptions) {
	if opts.ForceSoftware {
		b.swOptsSeen.Store(true)
	}
}
func (b *capBoundaryBackend) canFallbackSoftware() bool { return b.allowSW && !b.swOptsSeen.Load() }
func (b *capBoundaryBackend) usingSoftware() bool       { return b.swOptsSeen.Load() }
func (b *capBoundaryBackend) abandonedOverflow() bool   { return b.ensureQuota().Overflow() }
func (b *capBoundaryBackend) abandonedExhausted() bool  { return b.ensureQuota().Exhausted() }
func (b *capBoundaryBackend) reset() {
	b.mu.Lock()
	ctx := b.ctx
	b.ctx = nil
	b.mu.Unlock()
	if ctx != nil {
		b.resets.Add(1)
		ctx.Close()
	}
}

func TestGPUAbandonedQuotaDualModeCap8AndCap16Boundaries(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		mode := "inline"
		if threaded {
			mode = "threaded"
		}
		t.Run(mode, func(t *testing.T) {
			t.Run("cap8_surface_recreate_vs_9_recoverGPU", func(t *testing.T) {
				t.Setenv(gpuErrorDialogEnv, "0")
				q := gpu.NewAbandonedQuota()
				q.Add(gpu.MaxAbandonedSurfaces - 1) // 7 pre-abandoned; 8th stays surface-level, 9th escalates
				backend := &capBoundaryBackend{
					quota:          q,
					presentStatus:  webgpu.SurfaceStatusError,
					failUntilReset: true,
				}
				plat := newScriptedPlatform()
				var recovered atomic.Bool
				err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, threaded, nil, nil, nil, func(app *App) {
					app.OnError(func(error) {})
					now := time.Unix(1000, 0)
					app.clock = &now
					app.OpenWindow(WindowOptions{Title: "Cap8vs9", Width: 160, Height: 120}, newView(func(*Cx) Element { return Div().Size(80) }))
					go func() {
						deadline := time.Now().Add(4 * time.Second)
						for time.Now().Before(deadline) {
							done := make(chan bool, 1)
							app.Post(func() {
								if q.Overflow() && backend.resets.Load() >= 1 && !app.gpuRecovering &&
									len(app.windows) > 0 && app.windows[0].surfaceState == surfaceReady && !app.windows[0].visualStale {
									recovered.Store(true)
									done <- true
									return
								}
								if len(app.timers) > 0 {
									now = now.Add(1100 * time.Millisecond)
									app.runTimers()
								}
								done <- false
							})
							select {
							case ok := <-done:
								if ok {
									app.Post(func() { app.Quit() })
									return
								}
							case <-time.After(time.Second):
								return
							}
							time.Sleep(5 * time.Millisecond)
						}
						app.Post(func() { app.Quit() })
					}()
				})
				if err != nil {
					t.Fatalf("%s cap 8/9 Run = %v, want nil", mode, err)
				}
				if !recovered.Load() {
					t.Fatalf("%s cap 8/9 timed out waiting for device recovery completion", mode)
				}
				if !q.Overflow() || q.Count() != gpu.MaxAbandonedSurfaces+1 {
					t.Fatalf("%s final count=%d overflow=%v, want %d/true", mode, q.Count(), q.Overflow(), gpu.MaxAbandonedSurfaces+1)
				}
				backend.mu.Lock()
				devs := len(backend.devices)
				backend.mu.Unlock()
				if devs != 2 {
					t.Fatalf("%s devices = %d, want 2 (1 surface recreate at 8, 1 recoverGPU at 9)", mode, devs)
				}
			})

			t.Run("cap17_exhausts_fatal_zero_recovery_zero_software", func(t *testing.T) {
				t.Setenv(gpuErrorDialogEnv, "0")
				q := gpu.NewAbandonedQuota()
				q.Add(gpu.MaxProcessAbandonedSurfaces) // 16; first failed present pushes to 17
				backend := &capBoundaryBackend{
					quota:         q,
					allowSW:       true,
					presentStatus: webgpu.SurfaceStatusError,
				}
				plat := newScriptedPlatform()
				var onErrCalls atomic.Int32
				err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, threaded, nil, nil, nil, func(app *App) {
					app.OnError(func(error) { onErrCalls.Add(1) })
					app.OpenWindow(WindowOptions{Title: "Cap17", Width: 160, Height: 120}, newView(func(*Cx) Element { return Div().Size(80) }))
				})
				var ge *GPUError
				if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
					t.Fatalf("%s cap17 Run = %v, want GPUStageDeviceLost", mode, err)
				}
				if onErrCalls.Load() != 1 {
					t.Fatalf("%s OnError calls = %d, want 1", mode, onErrCalls.Load())
				}
				if backend.swOptsSeen.Load() {
					t.Fatalf("%s attempted ForceSoftware fallback when exhausted", mode)
				}
				backend.mu.Lock()
				devs := len(backend.devices)
				backend.mu.Unlock()
				if devs != 1 {
					t.Fatalf("%s devices created = %d, want 1 (zero new devices)", mode, devs)
				}
				if resets := backend.resets.Load(); resets > 1 {
					t.Fatalf("%s resets = %d, want <= 1 (shutdown only, 0 recovery resets)", mode, resets)
				}
			})
		})
	}

	t.Run("late_newSurface_exhausts_17_with_idle_sibling", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		q := gpu.NewAbandonedQuota()
		backend := &capBoundaryBackend{
			quota:         q,
			enterCreate:   make(chan struct{}),
			unblockCreate: make(chan struct{}),
		}
		plat := newScriptedPlatform()
		var onErrCalls atomic.Int32
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) { onErrCalls.Add(1) })
			w2 := app.OpenWindow(WindowOptions{Title: "IdleSibling", Width: 160, Height: 120}, newView(func(*Cx) Element { return Div().Size(80) }))
			w1 := app.OpenWindow(WindowOptions{Title: "ClosingWindow", Width: 160, Height: 120}, newView(func(*Cx) Element { return Div().Size(80) }))
			go func() {
				// Wait until sibling w2 reaches surfaceReady and sits completely idle.
				waitReady := time.Now().Add(3 * time.Second)
				ready := false
				for time.Now().Before(waitReady) && !ready {
					ch := make(chan bool, 1)
					app.Post(func() {
						ch <- w2.rt != nil && w2.rt.surfaceState == surfaceReady && !w2.rt.visualStale &&
							w1.rt != nil && w1.rt.surfaceState == surfaceReady
					})
					if <-ch {
						ready = true
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				if !ready {
					app.Post(func() { app.Quit() })
					return
				}

				// Seed 16 abandoned handles, block w1's newSurface, close w1 so UI times out at 16,
				// then unblock w1's late 17th handle while w2 remains completely idle.
				q.Add(gpu.MaxProcessAbandonedSurfaces)
				backend.mu.Lock()
				backend.blockNewSurf = true
				backend.mu.Unlock()
				app.Post(func() {
					w1.rt.scheduleSurfaceRecreate(&GPUError{Stage: GPUStageSurface})
					now := app.now().Add(200 * time.Millisecond)
					app.clock = &now
					app.runTimers()
				})

				select {
				case <-backend.enterCreate:
				case <-time.After(2 * time.Second):
					app.Post(func() { app.Quit() })
					return
				}

				timedOutCh := make(chan bool, 1)
				app.Post(func() {
					te := app.executor.(*threadedRenderExecutor)
					timedOutCh <- !te.stopWindowBounded(w1.rt, 5*time.Millisecond)
				})
				if !<-timedOutCh || q.Count() != gpu.MaxProcessAbandonedSurfaces {
					close(backend.unblockCreate)
					app.Post(func() { app.Quit() })
					return
				}

				// Unblock late 17th handle while w2 stays completely idle -> immediate fatal shutdown.
				close(backend.unblockCreate)
			}()
		})

		var ge *GPUError
		if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
			t.Fatalf("late 17th handle Run = %v, want GPUStageDeviceLost", err)
		}
		if onErrCalls.Load() != 1 {
			t.Fatalf("OnError calls = %d, want 1", onErrCalls.Load())
		}
		if q.Count() != gpu.MaxProcessAbandonedSurfaces+1 {
			t.Fatalf("final quota count = %d, want %d", q.Count(), gpu.MaxProcessAbandonedSurfaces+1)
		}
		backend.mu.Lock()
		devs := len(backend.devices)
		backend.mu.Unlock()
		if devs != 1 {
			t.Fatalf("devices created = %d, want 1 (zero new devices opened)", devs)
		}
		if resets := backend.resets.Load(); resets > 1 {
			t.Fatalf("resets = %d, want <= 1 (shutdown only, zero recovery dispatches)", resets)
		}
		for _, w := range plat.windows {
			if !w.closed.Load() {
				t.Fatal("idle sibling window was not closed on late 17th abandoned fatal")
			}
		}
	})
}

type deferredCloseScriptedWindow struct {
	*scriptedWindow
	holds atomic.Int32
}

func (w *deferredCloseScriptedWindow) HoldDestroy() func() {
	w.holds.Add(1)
	return func() {}
}

type deferredCloseScriptedPlatform struct {
	*scriptedPlatform
	deferTitle string
	deferred   *deferredCloseScriptedWindow
}

func (p *deferredCloseScriptedPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	win, err := p.scriptedPlatform.NewWindow(opts, h)
	if err != nil {
		return nil, err
	}
	if opts.Title == p.deferTitle {
		dw := &deferredCloseScriptedWindow{scriptedWindow: win.(*scriptedWindow)}
		p.mu.Lock()
		p.deferred = dw
		p.mu.Unlock()
		return dw, nil
	}
	return win, nil
}

type latePresentHookDevice struct {
	*webgputest.Device
	armed             atomic.Bool
	failOnPresent     atomic.Bool
	loseOnFailure     bool
	blockProbe        atomic.Bool
	blockedProbeCalls atomic.Int32
	enterPresent      chan struct{}
	unblockPresent    chan struct{}
	unblockProbe      chan struct{}
}

func (d *latePresentHookDevice) Present(s webgpu.Surface) webgpu.SurfaceStatus {
	if d.armed.Swap(false) {
		close(d.enterPresent)
		<-d.unblockPresent
	}
	if d.failOnPresent.Load() {
		d.Device.PresentStatus = webgpu.SurfaceStatusLost
		if d.loseOnFailure {
			defer d.Device.LoseDevice()
		}
	}
	return d.Device.Present(s)
}

func (d *latePresentHookDevice) DeviceLost() bool {
	if d.blockProbe.Load() {
		d.blockedProbeCalls.Add(1)
		<-d.unblockProbe
	}
	return d.Device.DeviceLost()
}

func TestGPURecoveryPresentFailureAfterSourceClose(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	for _, tc := range []struct {
		name         string
		seed         int
		loseDevice   bool
		stale        bool
		closeOnError bool
		wantStage    GPUStage
	}{
		{name: "device_loss", loseDevice: true, wantStage: GPUStageDeviceLost},
		{name: "overflow_8_to_9", seed: gpu.MaxAbandonedSurfaces, wantStage: GPUStageSurface},
		{name: "exhausted_16_to_17", seed: gpu.MaxProcessAbandonedSurfaces, wantStage: GPUStageDeviceLost},
		{name: "stale_epoch", loseDevice: true, stale: true},
		{name: "close_sibling_in_OnError", loseDevice: true, closeOnError: true, wantStage: GPUStageDeviceLost},
		{name: "surface_only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dev := &latePresentHookDevice{
				loseOnFailure:  tc.loseDevice,
				enterPresent:   make(chan struct{}),
				unblockPresent: make(chan struct{}),
			}
			backend := &capBoundaryBackend{
				quota: gpu.NewAbandonedQuota(),
				wrapDevice: func(d *webgputest.Device) webgpu.Device {
					if dev.Device != nil {
						return d // Recovery gets a healthy device.
					}
					dev.Device = d
					return dev
				},
			}
			plat := &deferredCloseScriptedPlatform{scriptedPlatform: newScriptedPlatform(), deferTitle: "W1"}
			app := newApp(plat, testFonts(t))
			app.gpu = backend
			exec := newThreadedRenderExecutor(app, backend)
			app.executor = exec
			defer app.shutdown()
			unblock := sync.OnceFunc(func() { close(dev.unblockPresent) })
			defer unblock()

			w1 := app.OpenWindow(WindowOptions{Title: "W1"}, emptyView())
			w2 := app.OpenWindow(WindowOptions{Title: "W2"}, emptyView())
			var reports []error
			app.OnError(func(err error) {
				reports = append(reports, err)
				if tc.closeOnError {
					w2.Close()
				}
			})
			waitForCond(t, "both initial presents", 3*time.Second, func() bool {
				plat.drain()
				return w1.rt.visualGen != 0 && !w1.rt.visualStale && w2.rt.visualGen != 0 && !w2.rt.visualStale
			})

			epoch, gen := app.deviceEpoch, w2.rt.surfaceGen
			backend.quota.Add(tc.seed)
			dev.failOnPresent.Store(true)
			dev.armed.Store(true)
			w1.rt.markDirty()
			w1.rt.produceFrame(true)
			if !waitSignalOrQuit(dev.enterPresent, plat.scriptedPlatform, 3*time.Second) {
				t.Fatal("W1 did not enter Present")
			}
			w1.Close()
			if !w1.rt.closed || plat.deferred.holds.Load() != 1 || app.deviceEpoch != epoch {
				t.Fatal("W1 did not close normally on the shared device")
			}
			if tc.stale {
				app.recoverGPUWithCause(nil) // Supersede W1's in-flight device epoch.
			}
			unblock()

			// The close command runs after Present, so its receipt fences the failure.
			waitForCond(t, "W1 close receipt", 3*time.Second, func() bool {
				exec.mu.Lock()
				defer exec.mu.Unlock()
				return exec.slots[w1.rt] == nil
			})
			exec.drainReceipts()
			plat.drain()
			if count := backend.quota.Count(); count != tc.seed+1 {
				t.Fatalf("abandoned surfaces = %d, want %d", count, tc.seed+1)
			}
			var ge *GPUError
			if tc.wantStage == 0 {
				if len(reports) != 0 {
					t.Fatalf("unexpected OnError: %v", reports)
				}
			} else if len(reports) != 1 || !errors.As(reports[0], &ge) || ge.Stage != tc.wantStage {
				t.Fatalf("OnError = %v, want one %s error", reports, tc.wantStage)
			}
			switch {
			case backend.quota.Exhausted():
				if app.gpuFatalErr == nil || app.gpuFatalErr.Stage != GPUStageDeviceLost || !w2.rt.closed || app.deviceEpoch != epoch {
					t.Fatal("exhaustion did not terminate W2 without recovery")
				}
			case tc.closeOnError:
				if !w2.rt.closed || !app.quitting || app.deviceEpoch != epoch || !app.gpuRecoveryStart.IsZero() {
					t.Fatal("closing W2 in OnError did not stop recovery")
				}
			case tc.loseDevice || backend.quota.Overflow():
				waitForCond(t, "W2 recovery present", 3*time.Second, func() bool {
					plat.drain()
					return !w2.rt.closed && w2.rt.surfaceState == surfaceReady && !w2.rt.awaitingRecoveryPresent &&
						!w2.rt.visualStale && app.gpuRecoveryStart.IsZero()
				})
				if app.deviceEpoch != epoch+1 || w2.rt.surfaceGen != gen+1 || backend.resets.Load() != 1 {
					t.Fatalf("expected exactly one recovery: epoch=%d W2 generation=%d resets=%d", app.deviceEpoch, w2.rt.surfaceGen, backend.resets.Load())
				}
			default:
				if w2.rt.closed || app.deviceEpoch != epoch || w2.rt.surfaceGen != gen {
					t.Fatal("W1 surface failure disturbed W2")
				}
			}
		})
	}
}

func TestGPUAbandonedQuotaLateCloseAndFallbackExhaustion(t *testing.T) {
	t.Run("late_failing_present_after_normal_close_exhausts_17_terminates_sibling", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		q := gpu.NewAbandonedQuota()
		dev := &latePresentHookDevice{
			enterPresent:   make(chan struct{}),
			unblockPresent: make(chan struct{}),
		}
		var gateOnce sync.Once
		unlock := func() { gateOnce.Do(func() { close(dev.unblockPresent) }) }
		defer unlock()

		backend := &capBoundaryBackend{
			quota: q,
			wrapDevice: func(d *webgputest.Device) webgpu.Device {
				dev.Device = d
				return dev
			},
		}

		plat := &deferredCloseScriptedPlatform{
			scriptedPlatform: newScriptedPlatform(),
			deferTitle:       "NormalClose",
		}
		var onErrCalls atomic.Int32
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) { onErrCalls.Add(1) })
			w2 := app.OpenWindow(WindowOptions{Title: "IdleSibling", Width: 160, Height: 120}, newView(func(*Cx) Element { return Div().Size(80) }))
			w1View := newView(func(*Cx) Element { return Div().Size(80) })
			w1 := app.OpenWindow(WindowOptions{Title: "NormalClose", Width: 160, Height: 120}, w1View)
			go func() {
				deadline := time.Now().Add(3 * time.Second)
				ready := false
				for time.Now().Before(deadline) {
					ch := make(chan bool, 1)
					app.Post(func() {
						ch <- w2.rt != nil && w2.rt.surfaceState == surfaceReady && !w2.rt.visualStale &&
							w1.rt != nil && w1.rt.surfaceState == surfaceReady && !w1.rt.visualStale
					})
					if <-ch {
						ready = true
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				if !ready {
					unlock()
					app.Post(func() { app.Quit() })
					return
				}

				// Push quota to exact process limit (16), block w1 in failing Present(),
				// close w1 normally via DeferredDestroy (w1.rt.closed=true + normal cmdCloseWindow),
				// then let late Present() fail -> 17 and verify sibling w2 terminates.
				q.Add(gpu.MaxProcessAbandonedSurfaces)
				dev.failOnPresent.Store(true)
				dev.armed.Store(true)
				app.Post(func() {
					w1.rt.invalidate(w1View)
					w1.rt.produceFrame(true)
				})

				select {
				case <-dev.enterPresent:
				case <-time.After(2 * time.Second):
					unlock()
					app.Post(func() { app.Quit() })
					return
				}

				closedCh := make(chan bool, 1)
				app.Post(func() {
					w1.Close()
					closedCh <- w1.rt.closed
				})
				if !<-closedCh {
					unlock()
					app.Post(func() { app.Quit() })
					return
				}
				unlock()
			}()
		})

		var ge *GPUError
		if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
			t.Fatalf("late failing Present after normal close Run = %v, want GPUStageDeviceLost", err)
		}
		if q.Count() != gpu.MaxProcessAbandonedSurfaces+1 {
			t.Fatalf("final quota count = %d, want %d", q.Count(), gpu.MaxProcessAbandonedSurfaces+1)
		}
		if plat.deferred == nil || plat.deferred.holds.Load() != 1 {
			t.Fatalf("expected DeferredDestroy normal close path, holds=%v", plat.deferred)
		}
		if onErrCalls.Load() != 1 {
			t.Fatalf("OnError calls = %d, want 1", onErrCalls.Load())
		}
		for _, w := range plat.windows {
			if !w.closed.Load() {
				t.Fatal("idle sibling window remained open after late 17th Present failure")
			}
		}
	})

	t.Run("fallback_to_inline_abandons_published_surfaces_and_exhausts_17", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		q := gpu.NewAbandonedQuota()
		dev := &latePresentHookDevice{
			enterPresent:   make(chan struct{}),
			unblockPresent: make(chan struct{}),
		}
		var gateOnce sync.Once
		unlock := func() { gateOnce.Do(func() { close(dev.unblockPresent) }) }
		defer unlock()

		backend := &capBoundaryBackend{
			quota: q,
			wrapDevice: func(d *webgputest.Device) webgpu.Device {
				dev.Device = d
				return dev
			},
		}

		plat := newScriptedPlatform()
		var onErrCalls atomic.Int32
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) { onErrCalls.Add(1) })
			wView := newView(func(*Cx) Element { return Div().Size(80) })
			w1 := app.OpenWindow(WindowOptions{Title: "StuckPresent", Width: 160, Height: 120}, wView)
			go func() {
				deadline := time.Now().Add(3 * time.Second)
				ready := false
				for time.Now().Before(deadline) {
					ch := make(chan bool, 1)
					app.Post(func() {
						ch <- w1.rt != nil && w1.rt.surfaceState == surfaceReady && !w1.rt.visualStale
					})
					if <-ch {
						ready = true
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				if !ready {
					unlock()
					app.Post(func() { app.Quit() })
					return
				}

				q.Add(gpu.MaxProcessAbandonedSurfaces)
				dev.armed.Store(true)
				app.Post(func() {
					w1.rt.invalidate(wView)
					w1.rt.produceFrame(true)
				})

				select {
				case <-dev.enterPresent:
				case <-time.After(2 * time.Second):
					unlock()
					app.Post(func() { app.Quit() })
					return
				}

				// Keep render thread blocked while fallbackToInline runs: shutdown times out
				// with stopping=true, then markAllSlotsAbandoned immediately abandons w1's
				// published Surface -> 17 and notifies App.post without waiting for exit.
				app.Post(func() {
					app.newGPUBackendFn = func() gpuBackend { return &capBoundaryBackend{quota: q} }
					app.fallbackToInline()
				})
			}()
		})

		// unlock runs in defer AFTER runWithPlatform already exited fatally.
		var ge *GPUError
		if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
			t.Fatalf("fallbackToInline abandoned exhaustion Run = %v, want GPUStageDeviceLost", err)
		}
		if q.Count() != gpu.MaxProcessAbandonedSurfaces+1 {
			t.Fatalf("quota count immediately on fallback exhaustion = %d, want %d", q.Count(), gpu.MaxProcessAbandonedSurfaces+1)
		}
		if !plat.renderAbandoned.Load() {
			t.Fatal("expected platform ShutdownSafety.MarkRenderThreadAbandoned to be notified")
		}
		if onErrCalls.Load() == 0 {
			t.Fatal("expected OnError notification on fallback exhaustion")
		}
	})

	t.Run("late_failing_present_exhausts_17_bypasses_blocking_device_lost_probe", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		q := gpu.NewAbandonedQuota()
		dev := &latePresentHookDevice{
			enterPresent:   make(chan struct{}),
			unblockPresent: make(chan struct{}),
			unblockProbe:   make(chan struct{}),
		}
		var presentOnce, probeOnce sync.Once
		unlockPresent := func() { presentOnce.Do(func() { close(dev.unblockPresent) }) }
		unlockProbe := func() { probeOnce.Do(func() { close(dev.unblockProbe) }) }
		defer unlockProbe()
		defer unlockPresent()

		backend := &capBoundaryBackend{
			quota: q,
			wrapDevice: func(d *webgputest.Device) webgpu.Device {
				dev.Device = d
				return dev
			},
		}

		plat := &deferredCloseScriptedPlatform{
			scriptedPlatform: newScriptedPlatform(),
			deferTitle:       "NormalClose",
		}
		var onErrCalls atomic.Int32
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) { onErrCalls.Add(1) })
			w2 := app.OpenWindow(WindowOptions{Title: "IdleSibling", Width: 160, Height: 120}, newView(func(*Cx) Element { return Div().Size(80) }))
			w1View := newView(func(*Cx) Element { return Div().Size(80) })
			w1 := app.OpenWindow(WindowOptions{Title: "NormalClose", Width: 160, Height: 120}, w1View)
			go func() {
				deadline := time.Now().Add(3 * time.Second)
				ready := false
				for time.Now().Before(deadline) {
					ch := make(chan bool, 1)
					app.Post(func() {
						ch <- w2.rt != nil && w2.rt.surfaceState == surfaceReady && !w2.rt.visualStale &&
							w1.rt != nil && w1.rt.surfaceState == surfaceReady && !w1.rt.visualStale
					})
					if <-ch {
						ready = true
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				if !ready {
					unlockPresent()
					app.Post(func() { app.Quit() })
					return
				}

				q.Add(gpu.MaxProcessAbandonedSurfaces)
				dev.failOnPresent.Store(true)
				dev.armed.Store(true)
				app.Post(func() {
					w1.rt.invalidate(w1View)
					w1.rt.produceFrame(true)
				})

				select {
				case <-dev.enterPresent:
				case <-time.After(2 * time.Second):
					unlockPresent()
					app.Post(func() { app.Quit() })
					return
				}

				closedCh := make(chan bool, 1)
				app.Post(func() {
					w1.Close()
					closedCh <- w1.rt.closed
				})
				if !<-closedCh {
					unlockPresent()
					app.Post(func() { app.Quit() })
					return
				}

				// Arm blocking DeviceLost() probe before releasing Present(); the 17th
				// abandoned surface must short-circuit before calling DeviceLost().
				dev.blockProbe.Store(true)
				unlockPresent()
			}()
		})

		var ge *GPUError
		if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
			t.Fatalf("late failing Present with blocking DeviceLost probe Run = %v, want GPUStageDeviceLost", err)
		}
		if q.Count() != gpu.MaxProcessAbandonedSurfaces+1 {
			t.Fatalf("final quota count = %d, want %d", q.Count(), gpu.MaxProcessAbandonedSurfaces+1)
		}
		if calls := dev.blockedProbeCalls.Load(); calls != 0 {
			t.Fatalf("DeviceLost() probe called %d times after 17th Present failure, want 0", calls)
		}
		if onErrCalls.Load() != 1 {
			t.Fatalf("OnError calls = %d, want 1", onErrCalls.Load())
		}
		for _, w := range plat.windows {
			if !w.closed.Load() {
				t.Fatal("idle sibling window remained open after late 17th Present failure")
			}
		}
	})
}

func TestGPUSurfaceRevokedWithDeviceLostNotClassifiedAsRevoked(t *testing.T) {
	q := gpu.NewAbandonedQuota()
	dev := webgputest.New()
	dev.Strict = true
	ctx, err := gpu.NewContextWithQuota(dev, q)
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()

	surf, err := ctx.NewSurface(platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := surf.Configure(160, 120); err != nil {
		t.Fatal(err)
	}

	dev.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusOptimal}}
	checks := 0
	surf.SetNextValidator(func() bool {
		checks++
		if checks == 2 {
			dev.LoseDevice()
			return false
		}
		return true
	})

	var sc scene.Scene
	sc.Reset(160, 120, scene.Color{A: 1})
	rawErr := surf.Render(&sc, nil)
	uiErr := surfaceRenderError(rawErr)
	if errors.Is(uiErr, errRevoked) || errors.Is(uiErr, errSkipped) {
		t.Fatalf("surfaceRenderError classified revoked+DeviceLost as skipped/revoked: raw=%v ui=%v", rawErr, uiErr)
	}
	if got := outcomeForError(uiErr); got != renderFailed {
		t.Fatalf("outcomeForError(%v) = %v, want renderFailed", uiErr, got)
	}
	if gpuErr := wrapGPUError(GPUStageSurface, uiErr); gpuErr == nil || gpuErr.Stage != GPUStageDeviceLost {
		t.Fatalf("wrapGPUError = %v, want GPUStageDeviceLost", gpuErr)
	}
	if q.Count() != 1 || len(dev.Violations) != 0 {
		t.Fatalf("quota=%d violations=%v, want 1 / empty", q.Count(), dev.Violations)
	}
}
