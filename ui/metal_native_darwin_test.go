//go:build darwin && !ios && arm64 && ambi_metal_native

package ui

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

const metalNativeGUIChildEnv = "AMBI_METAL_NATIVE_GUI_CHILD"

var metalNativeChildRunners = map[string]func() error{
	"window_matrix": runMetalNativeGUIWindowMatrixChild,
}

func maybeRunMetalNativeGUIChild() {
	mode := os.Getenv(metalNativeGUIChildEnv)
	if mode == "" {
		return
	}
	runner, ok := metalNativeChildRunners[mode]
	if !ok {
		fmt.Fprintf(os.Stderr, "unknown %s=%q\n", metalNativeGUIChildEnv, mode)
		os.Exit(2)
	}
	if err := runner(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func setScreenshotOpenFailureForTest(t *testing.T) GPUStage {
	t.Helper()
	t.Setenv("AMBI_WGPU_LIB", "/nonexistent/wgpu/library/path")
	t.Setenv("AMBI_GPU_ADAPTER", "software")
	return GPUStageAdapter
}

func runMetalNativeGUISubprocess(t *testing.T, mode string, extraEnv ...string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	env := make([]string, 0, len(os.Environ())+len(extraEnv)+3)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, metalNativeGUIChildEnv+"=") || strings.HasPrefix(kv, "AMBI_WGPU_LIB=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		metalNativeGUIChildEnv+"="+mode,
		"AMBI_WGPU_LIB="+filepath.Join(t.TempDir(), "nonexistent_wgpu.dylib"),
	)
	env = append(env, extraEnv...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("native Metal GUI child %q failed: %v\n%s", mode, err, out)
	}
}

const maxCStringLen = 64 << 10

var (
	dyldOnce         sync.Once
	dyldErr          error
	dyldImageCount   func() uint32
	dyldGetImageName func(uint32) *byte
	objcUTF8String   func(objc.ID, objc.SEL) *byte
)

func cStringAt(ptr *byte) string {
	if ptr == nil {
		return ""
	}
	base := unsafe.Pointer(ptr)
	var n int
	for n < maxCStringLen && *(*byte)(unsafe.Add(base, n)) != 0 {
		n++
	}
	return string(unsafe.Slice(ptr, n))
}

func initDarwinRuntimeSymbols() error {
	dyldOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			dyldErr = fmt.Errorf("dlopen libSystem: %w", err)
			return
		}
		countSym, err := purego.Dlsym(lib, "_dyld_image_count")
		if err != nil {
			dyldErr = fmt.Errorf("dlsym _dyld_image_count: %w", err)
			return
		}
		nameSym, err := purego.Dlsym(lib, "_dyld_get_image_name")
		if err != nil {
			dyldErr = fmt.Errorf("dlsym _dyld_get_image_name: %w", err)
			return
		}
		libObjC, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			dyldErr = fmt.Errorf("dlopen libobjc: %w", err)
			return
		}
		msgSendSym, err := purego.Dlsym(libObjC, "objc_msgSend")
		if err != nil {
			dyldErr = fmt.Errorf("dlsym objc_msgSend: %w", err)
			return
		}
		purego.RegisterFunc(&dyldImageCount, countSym)
		purego.RegisterFunc(&dyldGetImageName, nameSym)
		purego.RegisterFunc(&objcUTF8String, msgSendSym)
	})
	return dyldErr
}

func darwinLoadedImages() ([]string, error) {
	if err := initDarwinRuntimeSymbols(); err != nil {
		return nil, err
	}
	count := dyldImageCount()
	images := make([]string, 0, count)
	for i := range count {
		if name := cStringAt(dyldGetImageName(i)); name != "" {
			images = append(images, name)
		}
	}
	return images, nil
}

func assertNoWGPULoaded(images []string) error {
	var sawMetal bool
	for _, img := range images {
		base := filepath.Base(strings.ToLower(img))
		if strings.Contains(base, "wgpu_native") || strings.Contains(base, "libwgpu") {
			return fmt.Errorf("unexpected wgpu image loaded: %s", img)
		}
		if strings.Contains(img, "/Metal.framework/") {
			sawMetal = true
		}
	}
	if !sawMetal {
		return errors.New("expected Metal.framework to be loaded in process")
	}
	return nil
}

func verifyNoWGPUInProcess(t *testing.T) {
	t.Helper()
	imgs, err := darwinLoadedImages()
	if err != nil {
		t.Fatal(err)
	}
	if err := assertNoWGPULoaded(imgs); err != nil {
		t.Fatal(err)
	}
}

func verifyNoWGPUError() error {
	imgs, err := darwinLoadedImages()
	if err != nil {
		return err
	}
	return assertNoWGPULoaded(imgs)
}

func findDarwinWindowByTitle(want string) objc.ID {
	if err := initDarwinRuntimeSymbols(); err != nil {
		return 0
	}
	nsApp := objc.ID(objc.GetClass("NSApplication")).Send(objc.RegisterName("sharedApplication"))
	if nsApp == 0 {
		return 0
	}
	windows := nsApp.Send(objc.RegisterName("windows"))
	if windows == 0 {
		return 0
	}
	count := uint64(windows.Send(objc.RegisterName("count")))
	selObjAt := objc.RegisterName("objectAtIndex:")
	selTitle := objc.RegisterName("title")
	selUTF8 := objc.RegisterName("UTF8String")
	for i := uint64(0); i < count; i++ {
		nw := windows.Send(selObjAt, i)
		if nw == 0 {
			continue
		}
		titleObj := nw.Send(selTitle)
		if titleObj == 0 {
			continue
		}
		if cStringAt(objcUTF8String(titleObj, selUTF8)) == want {
			return nw
		}
	}
	return 0
}

func TestMetalNativeBackendContract(t *testing.T) {
	t.Setenv("AMBI_WGPU_LIB", filepath.Join(t.TempDir(), "nonexistent_wgpu.dylib"))
	fonts, err := text.NewFontSystem(text.Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fonts.Close()

	gb := newGPUBackend()
	b, ok := gb.(*contextGPUBackend)
	if !ok {
		t.Fatalf("newGPUBackend() type = %T, want *contextGPUBackend", gb)
	}
	if b.canFallbackSoftware() {
		t.Fatal("native Metal backend must not allow software fallback")
	}
	defer b.reset()

	var sc scene.Scene
	sc.Reset(80, 40, scene.Color{R: 1, G: 1, B: 1, A: 1})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 0, W: 40, H: 40}, Fill: scene.Color{R: 1, A: 1}})

	img, err := b.renderImage(&sc, fonts)
	if err != nil {
		t.Fatalf("native Metal renderImage failed: %v", err)
	}
	if b.offscreen == nil {
		t.Fatal("expected offscreen context to be created")
	}
	if got := b.offscreen.Adapter().Backend; got != webgpu.BackendMetal {
		t.Fatalf("adapter backend = %v, want Metal", got)
	}
	md, ok := b.driver.(*metalDriver)
	if !ok || md.lastReport == nil || md.lastReport.MaxInFlight != 3 {
		t.Fatalf("unexpected metal driver report: %+v", b.driver)
	}
	if px := img.RGBAAt(20, 20); px != (color.RGBA{R: 255, A: 255}) {
		t.Fatalf("swatch pixel = %+v, want {255 0 0 255}", px)
	}
	if px := img.RGBAAt(60, 20); px != (color.RGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Fatalf("background pixel = %+v, want {255 255 255 255}", px)
	}
	verifyNoWGPUInProcess(t)
}

func TestMetalNativeThreadedOffscreenScreenshot(t *testing.T) {
	t.Setenv("AMBI_WGPU_LIB", filepath.Join(t.TempDir(), "nonexistent_wgpu.dylib"))
	backend := newGPUBackend()
	view := newView(func(*Cx) Element {
		return Div().ID("root").Column().Width(160).Height(120).Background(White).
			Child(Div().ID("swatch").Width(80).Height(40).Background(RGB(0xff0000))).
			Child(Text("Hi").ID("txt").FontSize(24).TextColor(Black))
	})
	h := NewHeadless(view, HeadlessOptions{Width: 160, Height: 120, Scale: 1, ManualClock: true})
	defer h.Close()

	var exec *threadedRenderExecutor
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		exec.signal = newExecutorSignal(platform.Platform(nil))
		h.app.executor = exec
	})
	defer h.do(func() {
		if exec != nil {
			exec.shutdown(nil)
		}
		h.app.executor = inlineRenderExecutor{}
	})

	img, err := h.Screenshot()
	if err != nil {
		t.Fatalf("threaded native Metal screenshot failed: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 160 || b.Dy() != 120 {
		t.Fatalf("screenshot bounds = %v, want 160x120", b)
	}
	if got := img.RGBAAt(40, 20); got != (color.RGBA{R: 255, A: 255}) {
		t.Fatalf("swatch pixel = %+v, want {255 0 0 255}", got)
	}
	if got := img.RGBAAt(140, 100); got != (color.RGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Fatalf("background pixel = %+v, want {255 255 255 255}", got)
	}
	foundInk := false
	for y := 40; y < 80 && !foundInk; y++ {
		for x := 0; x < 120; x++ {
			px := img.RGBAAt(x, y)
			if px.R < 200 || px.G < 200 || px.B < 200 {
				foundInk = true
				break
			}
		}
	}
	if !foundInk {
		t.Fatal("expected rasterized glyph pixels for \"Hi\"")
	}
	var stopped bool
	h.do(func() {
		exec.shutdown(nil)
		h.app.executor = inlineRenderExecutor{}
		stopped = exec.isStopped()
		exec = nil
	})
	if !stopped {
		t.Fatal("threadedRenderExecutor did not stop cleanly")
	}
	verifyNoWGPUInProcess(t)
}

func TestMetalNativeNoFallbackOnOpenFailure(t *testing.T) {
	t.Setenv("AMBI_WGPU_LIB", filepath.Join(t.TempDir(), "nonexistent_wgpu.dylib"))
	t.Setenv("AMBI_GPU_ADAPTER", "software")

	ctx, err := openGPUContext(nil)
	if ctx != nil || err == nil {
		t.Fatalf("openGPUContext(software) = (%v, %v), want error", ctx, err)
	}
	st, ok := webgpu.StageOf(err)
	if !ok || st != webgpu.StageAdapter {
		t.Fatalf("stage = (%v, %v), want StageAdapter (err=%v)", st, ok, err)
	}
	if !errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("expected ErrNoAdapter wrap, got %v", err)
	}
	if !strings.Contains(err.Error(), "no wgpu fallback") {
		t.Fatalf("error missing explicit no-fallback message: %v", err)
	}
	cb, ok := newGPUBackend().(configurableGPUBackend)
	if !ok || cb.canFallbackSoftware() {
		t.Fatalf("canFallbackSoftware = %v (ok=%v), want false", cb != nil && cb.canFallbackSoftware(), ok)
	}
	verifyNoWGPUInProcess(t)
}

func TestMetalNativeQuotaExhaustedSkipsOpen(t *testing.T) {
	t.Setenv("AMBI_WGPU_LIB", filepath.Join(t.TempDir(), "nonexistent_wgpu.dylib"))
	quota := gpu.NewAbandonedQuota()
	quota.Add(gpu.MaxProcessAbandonedSurfaces + 1)

	ctx, rep, err := openMetalGPUContextWithQuota(nil, gpuOpenOptions{}, quota)
	if ctx != nil {
		t.Fatalf("expected nil context when quota exhausted, got %v", ctx)
	}
	st, ok := webgpu.StageOf(err)
	if !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, err)
	}
	if rep == nil || rep.ErrorStage != webgpu.StageDeviceLost || rep.MaxInFlight != metalNativeMaxInFlight {
		t.Fatalf("unexpected OpenReport: %+v", rep)
	}
}

func TestMetalNativeScreenshotReusesSharedBackendAndNeverLoadsWGPU(t *testing.T) {
	t.Setenv("AMBI_WGPU_LIB", filepath.Join(t.TempDir(), "nonexistent_wgpu.dylib"))
	backend := newGPUBackend().(*contextGPUBackend)
	defer backend.reset()

	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Size(64).Background(RGB(0x00aa00))
	}), HeadlessOptions{Width: 64, Height: 64, Scale: 1, ManualClock: true})
	defer h.Close()

	h.do(func() {
		h.app.gpu = backend
	})
	img, err := h.Screenshot()
	if err != nil {
		t.Fatalf("headless screenshot via native Metal failed: %v", err)
	}
	if px := img.RGBAAt(32, 32); px != (color.RGBA{G: 0xaa, A: 255}) {
		t.Fatalf("pixel = %+v, want {0 170 0 255}", px)
	}
	h.do(func() {
		if activeSharedContext(backend) != nil {
			t.Fatal("expected nil active window context before opening any window")
		}
		if h.app.offscreen == nil {
			t.Fatal("expected offscreen context to be cached on app")
		}
	})
	verifyNoWGPUInProcess(t)
}

func TestMetalNativeOffscreenReusesActiveWindowContext(t *testing.T) {
	t.Setenv("AMBI_WGPU_LIB", filepath.Join(t.TempDir(), "nonexistent_wgpu.dylib"))
	if err := initDarwinRuntimeSymbols(); err != nil {
		t.Fatal(err)
	}
	// Trigger QuartzCore load before querying CAMetalLayer.
	if _, err := purego.Dlopen("/System/Library/Frameworks/QuartzCore.framework/QuartzCore", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err != nil {
		t.Fatal(err)
	}
	layerCls := objc.GetClass("CAMetalLayer")
	if layerCls == 0 {
		t.Fatal("CAMetalLayer class not found")
	}
	layer := objc.ID(layerCls).Send(objc.RegisterName("alloc")).Send(objc.RegisterName("init"))
	if layer == 0 {
		t.Fatal("failed to allocate CAMetalLayer")
	}
	defer layer.Send(objc.RegisterName("release"))

	backend := newGPUBackend().(*contextGPUBackend)
	defer backend.reset()
	surf, err := backend.newSurface(platform.SurfaceTarget{
		Kind:       platform.SurfaceMetalLayer,
		MetalLayer: uintptr(layer),
	})
	if err != nil {
		t.Fatalf("newSurface on bare CAMetalLayer failed: %v", err)
	}
	defer surf.Close()

	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Size(32).Background(RGB(0x0088ff))
	}), HeadlessOptions{Width: 32, Height: 32, Scale: 1, ManualClock: true})
	defer h.Close()

	hostImg := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := range 4 {
		for x := range 4 {
			hostImg.SetRGBA(x, y, color.RGBA{R: 255, G: 128, A: 255})
		}
	}
	var sc scene.Scene
	sc.Reset(32, 32, scene.Color{R: 1, G: 1, B: 1, A: 1})
	sc.AddImage(scene.Image{
		Key:     9001,
		Bounds:  scene.Rect{X: 0, Y: 0, W: 16, H: 16},
		Src:     hostImg,
		Opacity: 1,
		Host:    true,
	})

	var (
		framesBefore uint64
		cachedAfter  int
		cachedAfterR int
		img          *image.RGBA
		renderErr    error
	)
	h.do(func() {
		h.app.gpu = backend
		framesBefore = backend.ctx.Stats().Frames
		img, renderErr = renderOffscreenScene(h.app, &sc)
		if renderErr != nil {
			return
		}
		cachedAfter = backend.ctx.Stats().ImagesCached
		h.w.releaseShotTextures(&sc)
		cachedAfterR = backend.ctx.Stats().ImagesCached
		if h.app.offscreen != nil || backend.offscreen != nil {
			renderErr = errors.New("expected active window context reuse with nil app.offscreen and backend.offscreen")
		}
	})
	if renderErr != nil {
		t.Fatalf("inline offscreen reuse failed: %v", renderErr)
	}
	if backend.ctx.Stats().Frames != framesBefore+1 {
		t.Fatalf("shared context Frames = %d, want %d", backend.ctx.Stats().Frames, framesBefore+1)
	}
	if cachedAfter < 1 || cachedAfterR != 0 {
		t.Fatalf("host image cache count before/after releaseShotTextures = %d/%d, want >=1 and 0", cachedAfter, cachedAfterR)
	}
	if px := img.RGBAAt(8, 8); px.A < 250 || px.R < 245 || px.G < 115 || px.G > 140 {
		t.Fatalf("host image pixel = %+v, want orange", px)
	}
	verifyNoWGPUInProcess(t)
}

func TestMetalNativeGUIWindowMatrix(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to run native Metal real-window tests")
	}
	runMetalNativeGUISubprocess(t, "window_matrix")
}

func runMetalNativeGUIWindowMatrixChild() error {
	plat, err := newPlatform()
	if err != nil {
		return fmt.Errorf("newPlatform: %w", err)
	}
	fonts, err := text.NewFontSystem(text.Options{System: true})
	if err != nil {
		return fmt.Errorf("NewFontSystem: %w", err)
	}
	app := newApp(plat, fonts)
	backend := newGPUBackend().(*contextGPUBackend)
	if backend.canFallbackSoftware() {
		return errors.New("native Metal backend unexpectedly allows software fallback")
	}
	app.gpu = backend
	app.executor = selectRenderExecutor(app, true)
	exec := app.executor.(*threadedRenderExecutor)

	var (
		errMu   sync.Mutex
		appErrs []error
		winA    *Window
		winB    *Window
	)
	app.OnError(func(e error) {
		errMu.Lock()
		appErrs = append(appErrs, e)
		errMu.Unlock()
	})

	waitUI := func(what string, timeout time.Duration, cond func() bool) error {
		deadline := time.Now().Add(timeout)
		for {
			res := make(chan bool, 1)
			plat.Post(func() { res <- cond() })
			select {
			case ok := <-res:
				if ok {
					return nil
				}
			case <-time.After(2 * time.Second):
				return fmt.Errorf("UI post stalled waiting for %s", what)
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	var (
		pulseA, pulseB Animated[float32]
		mainLabel      atomic.Pointer[string]
	)
	initLabel := "Metal main"
	mainLabel.Store(&initLabel)

	viewA := newView(func(cx *Cx) Element {
		pulseA.Loop(cx, Timing{Duration: time.Second, Easing: Linear}, 0, 80)
		barW := 24 + pulseA.Value(cx)
		return Div().ID("root-a").Column().WidthFull().HeightFull().Background(RGB(0xf8fafc)).
			Child(Div().ID("swatch-a").Width(120).Height(48).Background(RGB(0xdc2626))).
			Child(Div().ID("bar-a").Width(barW).Height(12).Background(RGB(0x0284c7))).
			Child(Text(*mainLabel.Load()).ID("label-a").FontSize(16).TextColor(RGB(0x0f172a)))
	})
	viewB := newView(func(cx *Cx) Element {
		pulseB.Loop(cx, Timing{Duration: 900 * time.Millisecond, Easing: Linear}, 0, 60)
		barW := 20 + pulseB.Value(cx)
		return Div().ID("root-b").Column().WidthFull().HeightFull().Background(RGB(0xf1f5f9)).
			Child(Div().ID("bar-b").Width(barW).Height(14).Background(RGB(0x16a34a)))
	})

	phaseErr := make(chan error, 1)
	done := make(chan struct{})

	runErr := plat.Run(func() {
		app.watchSystemPreferences()
		app.watchScrollbarPreference()
		app.watchLocale()
		winA = app.OpenWindow(WindowOptions{Title: "Metal Main Matrix", Width: 320, Height: 240}, viewA)
		winB = app.OpenWindow(WindowOptions{Title: "Metal Popup Matrix", Width: 220, Height: 160, Parent: winA}, viewB)
		go func() {
			defer close(done)
			defer plat.Post(app.Quit)

			if err := verifyMetalMatrixPhases(plat, app, backend, exec, winA, winB, viewA, &mainLabel, waitUI); err != nil {
				phaseErr <- err
				return
			}
			plat.Post(func() { winA.Close() })
			phaseErr <- nil
		}()
	})
	<-done
	app.beginQuit()
	app.shutdown()

	select {
	case err := <-phaseErr:
		if err != nil {
			return err
		}
	default:
	}
	if runErr != nil {
		return fmt.Errorf("plat.Run: %w", runErr)
	}
	errMu.Lock()
	errsCopy := append([]error(nil), appErrs...)
	errMu.Unlock()
	if len(errsCopy) > 0 {
		return fmt.Errorf("app reported errors: %v", errsCopy)
	}
	if !exec.isStopped() {
		return errors.New("threadedRenderExecutor did not stop on shutdown")
	}
	return verifyNoWGPUError()
}

func verifyMetalMatrixPhases(
	plat platform.Platform,
	app *App,
	backend *contextGPUBackend,
	exec *threadedRenderExecutor,
	winA, winB *Window,
	viewA View,
	mainLabel *atomic.Pointer[string],
	waitUI func(string, time.Duration, func() bool) error,
) error {
	// Phase 1: dual-window startup + MaxInFlight=3 verification.
	if err := waitUI("dual-window initial presents", 6*time.Second, func() bool {
		return winA.rt.visualGen >= 1 && !winA.rt.visualStale &&
			winB.rt.visualGen >= 1 && !winB.rt.visualStale
	}); err != nil {
		return err
	}
	checkMeta := make(chan error, 1)
	plat.Post(func() {
		md, ok := backend.driver.(*metalDriver)
		if !ok || md.lastReport == nil || md.lastReport.MaxInFlight != 3 {
			checkMeta <- fmt.Errorf("unexpected metal driver report: %+v", backend.driver)
			return
		}
		if backend.ctx == nil || backend.ctx.Adapter().Backend != webgpu.BackendMetal {
			checkMeta <- fmt.Errorf("unexpected shared backend adapter: %v", backend.ctx)
			return
		}
		checkMeta <- nil
	})
	if err := <-checkMeta; err != nil {
		return err
	}

	// Phase 2: AmbiMetalLayer presentation feedback on both windows and popup isolation.
	if err := waitUI("presentation feedback on both windows", 6*time.Second, func() bool {
		return winA.rt.frameSched.lastPresentedSeq != 0 &&
			winB.rt.frameSched.lastPresentedSeq != 0
	}); err != nil {
		return err
	}
	var seqABefore, seqBBefore uint32
	snapSeq := make(chan struct{}, 1)
	plat.Post(func() {
		seqABefore = winA.rt.frameSched.lastPresentedSeq
		seqBBefore = winB.rt.frameSched.lastPresentedSeq
		snapSeq <- struct{}{}
	})
	<-snapSeq
	if seqABefore == seqBBefore {
		return fmt.Errorf("expected distinct submit sequences across main and popup windows, both %d", seqABefore)
	}
	plat.Post(func() { winB.Close() })
	prevSeqA := seqABefore
	advances := 0
	if err := waitUI("main feedback advances after popup close", 5*time.Second, func() bool {
		cur := winA.rt.frameSched.lastPresentedSeq
		if cur != 0 && seqAfter(cur, prevSeqA) {
			prevSeqA = cur
			advances++
		}
		return advances >= 2
	}); err != nil {
		return err
	}

	// Phase 3: resize + BackingScale drawable size check.
	var genBeforeResize uint64
	resizeDone := make(chan bool, 1)
	plat.Post(func() {
		genBeforeResize = winA.rt.visualGen
		nw := findDarwinWindowByTitle("Metal Main Matrix")
		if nw == 0 {
			resizeDone <- false
			return
		}
		nw.Send(objc.RegisterName("setContentSize:"), darwinNSSize{W: 440, H: 300})
		(*platformHandler)(winA.rt).Frame(platform.FrameInfo{SyncResize: true})
		resizeDone <- true
	})
	if !<-resizeDone {
		return errors.New("failed to locate Metal Main Matrix NSWindow for resize")
	}
	if err := waitUI("resized frame presented", 5*time.Second, func() bool {
		if winA.rt.width != 440 || winA.rt.height != 300 || winA.rt.visualGen <= genBeforeResize || winA.rt.visualStale {
			return false
		}
		sw, sh := winA.rt.surfaceSize()
		return sw == int(winA.rt.width*winA.rt.scale+0.5) && sh == int(winA.rt.height*winA.rt.scale+0.5)
	}); err != nil {
		return err
	}

	// Phase 4: genuine occlusion via miniaturize + recovery via deminiaturize.
	const occVisible = uint64(1 << 1)
	selOcc := objc.RegisterName("occlusionState")
	minDone := make(chan bool, 1)
	plat.Post(func() {
		nw := findDarwinWindowByTitle("Metal Main Matrix")
		if nw == 0 {
			minDone <- false
			return
		}
		nw.Send(objc.RegisterName("miniaturize:"), objc.ID(0))
		minDone <- true
	})
	if !<-minDone {
		return errors.New("failed to miniaturize Metal Main Matrix window")
	}
	if err := waitUI("window miniaturized occluded state", 5*time.Second, func() bool {
		nw := findDarwinWindowByTitle("Metal Main Matrix")
		return nw != 0 && uint64(nw.Send(selOcc))&occVisible == 0
	}); err != nil {
		return err
	}
	occludedLabel := "Metal occluded update"
	mainLabel.Store(&occludedLabel)
	plat.Post(func() { winA.rt.invalidate(viewA) })
	if err := waitUI("event loop responsive while occluded", 2*time.Second, func() bool { return true }); err != nil {
		return err
	}
	var genBeforeRestore uint64
	deminDone := make(chan bool, 1)
	plat.Post(func() {
		genBeforeRestore = winA.rt.visualGen
		nw := findDarwinWindowByTitle("Metal Main Matrix")
		if nw == 0 {
			deminDone <- false
			return
		}
		nw.Send(objc.RegisterName("deminiaturize:"), objc.ID(0))
		deminDone <- true
	})
	if !<-deminDone {
		return errors.New("failed to deminiaturize Metal Main Matrix window")
	}
	if err := waitUI("window restored from miniaturize occlusion", 6*time.Second, func() bool {
		nw := findDarwinWindowByTitle("Metal Main Matrix")
		return nw != 0 && uint64(nw.Send(selOcc))&occVisible != 0 &&
			winA.rt.visualGen > genBeforeRestore && !winA.rt.visualStale
	}); err != nil {
		return err
	}

	// Phase 5: Hide -> hidden dirty commit -> Activate recovery.
	plat.Post(func() { winA.Hide() })
	if err := waitUI("window hidden", 2*time.Second, func() bool {
		return !winA.Visible() && winA.rt.platHidden
	}); err != nil {
		return err
	}
	var genAfterHide uint64
	hiddenLabel := "Metal hidden update"
	mainLabel.Store(&hiddenLabel)
	hideDirtyDone := make(chan struct{}, 1)
	plat.Post(func() {
		genAfterHide = winA.rt.visualGen
		winA.rt.invalidate(viewA)
		hideDirtyDone <- struct{}{}
	})
	<-hideDirtyDone
	if err := waitUI("hidden dirty frame marked stale", 2*time.Second, func() bool {
		return !winA.Visible() && winA.rt.visualStale && winA.rt.visualGen == genAfterHide
	}); err != nil {
		return err
	}
	plat.Post(func() { winA.Activate() })
	if err := waitUI("frame presented after Activate", 5*time.Second, func() bool {
		return winA.Visible() && winA.rt.visualGen > genAfterHide && !winA.rt.visualStale
	}); err != nil {
		return err
	}

	// Phase 6: async screenshot reuses the shared native Metal context (both offscreen fields stay nil).
	type shotOut struct {
		img *image.RGBA
		err error
	}
	shotCh := make(chan shotOut, 1)
	var (
		surfW, surfH int
		winScale     float32
	)
	plat.Post(func() {
		winScale = winA.rt.scale
		surfW, surfH = winA.rt.surfaceSize()
		exec.renderScreenshot(winA.rt, winA.rt.presented.scene, func(img *image.RGBA, err error) {
			shotCh <- shotOut{img: img, err: err}
		})
	})
	select {
	case out := <-shotCh:
		if out.err != nil {
			return fmt.Errorf("async screenshot failed: %w", out.err)
		}
		if out.img.Bounds().Dx() != surfW || out.img.Bounds().Dy() != surfH {
			return fmt.Errorf("screenshot bounds %v, want %dx%d", out.img.Bounds(), surfW, surfH)
		}
		postCheck := make(chan error, 1)
		plat.Post(func() {
			if backend.ctx == nil {
				postCheck <- errors.New("expected active backend.ctx after async screenshot")
				return
			}
			if app.offscreen != nil || backend.offscreen != nil {
				postCheck <- fmt.Errorf("unexpected separate offscreen context after async screenshot: app=%v backend=%v", app.offscreen != nil, backend.offscreen != nil)
				return
			}
			postCheck <- nil
		})
		if err := <-postCheck; err != nil {
			return err
		}
		sc := float64(winScale)
		if sc <= 0 {
			sc = 1
		}
		sw := out.img.RGBAAt(int(60*sc), int(24*sc))
		bg := out.img.RGBAAt(int(260*sc), int(24*sc))
		if sw.A < 200 || sw.R < 180 || sw.R <= sw.B+80 {
			return fmt.Errorf("unexpected red swatch pixel %+v (scale=%v)", sw, sc)
		}
		if bg.A < 200 || bg.R < 200 || bg.G < 200 || bg.B < 200 {
			return fmt.Errorf("unexpected background pixel %+v (scale=%v)", bg, sc)
		}
	case <-time.After(5 * time.Second):
		return errors.New("async screenshot timed out")
	}
	return nil
}
