//go:build linux && !android && (amd64 || arm64)

package gpu

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/vulkannative"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/wayland"
	"github.com/linuxsong/ambi/internal/scene"
)

type waylandE2EHandler struct {
	mu      sync.Mutex
	resized bool
	bufW    int
	bufH    int
	sizer   platform.BufferSizer
}

func (h *waylandE2EHandler) Frame(platform.FrameInfo) {}
func (h *waylandE2EHandler) Resized(_, _, _ float32) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sizer != nil {
		h.bufW, h.bufH = h.sizer.BufferSize()
		if h.bufW > 0 && h.bufH > 0 {
			h.resized = true
		}
	}
}
func (h *waylandE2EHandler) StateChanged() {}
func (h *waylandE2EHandler) Moved()        {}
func (h *waylandE2EHandler) TitleBarChanged() {
}
func (h *waylandE2EHandler) WindowRegionAt(float32, float32) platform.WindowRegion {
	return platform.WindowRegionClient
}
func (h *waylandE2EHandler) Pointer(platform.PointerEvent)     {}
func (h *waylandE2EHandler) Scroll(platform.ScrollEvent)       {}
func (h *waylandE2EHandler) Key(platform.KeyEvent) bool        { return false }
func (h *waylandE2EHandler) Text(string)                       {}
func (h *waylandE2EHandler) Preedit(platform.PreeditEvent)     {}
func (h *waylandE2EHandler) IMECommit(platform.IMECommitEvent) {}
func (h *waylandE2EHandler) ReplaceText(int, int, string)      {}
func (h *waylandE2EHandler) SelectText(int, int)               {}
func (h *waylandE2EHandler) TextState() (platform.TextState, bool) {
	return platform.TextState{}, false
}
func (h *waylandE2EHandler) TextRect(int, int) (float32, float32, float32, float32, bool) {
	return 0, 0, 0, 0, false
}
func (h *waylandE2EHandler) TextIndexAt(float32, float32) int { return -1 }
func (h *waylandE2EHandler) FocusChanged(bool)                {}
func (h *waylandE2EHandler) VisibilityChanged(bool)           {}
func (h *waylandE2EHandler) CloseRequested() bool             { return true }
func (h *waylandE2EHandler) Closed()                          {}
func (h *waylandE2EHandler) AXAction(string, string)          {}
func (h *waylandE2EHandler) HostEvent(string, any)            {}

type trackingPresentFrame struct {
	inner  platform.PresentationFrame
	called atomic.Bool
}

func (f *trackingPresentFrame) BeforePresent() {
	f.called.Store(true)
	f.inner.BeforePresent()
}

func postWaylandUI(t *testing.T, p platform.Platform, fn func()) {
	t.Helper()
	done := make(chan struct{})
	p.Post(func() {
		defer close(done)
		fn()
	})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Wayland UI thread callback")
	}
}

func waitWaylandPreparedFrame(t *testing.T, p platform.Platform, presCtrl platform.PresentationController) platform.PresentationFrame {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var pf platform.PresentationFrame
		postWaylandUI(t, p, func() {
			pf = presCtrl.PreparePresent()
		})
		if pf != nil {
			return pf
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for non-nil PreparePresent frame")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func openTestWaylandWindow(t *testing.T, probe bool, w, h float32) (
	platform.Platform,
	platform.Window,
	platform.BufferSizer,
	platform.PresentationController,
	platform.SurfaceTarget,
) {
	t.Helper()
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" {
			t.Fatal("WAYLAND_DISPLAY not set with AMBI_REQUIRE_VULKAN=1")
		}
		t.Skip("WAYLAND_DISPLAY not set")
	}
	p, err := wayland.New(func(target platform.SurfaceTarget) error {
		if target.Kind != platform.SurfaceWayland || target.WaylandDisplay == 0 || target.WaylandSurface == 0 {
			return errors.New("invalid Wayland probe target")
		}
		if !probe {
			return nil
		}
		probeDev, probeRep, openErr := vulkannative.OpenWithOptions(vulkannative.OpenOptions{
			CompatibleSurface:       &target,
			SuppressDiagnosticPrint: true,
			MaxInFlight:             2,
		})
		if openErr != nil {
			return openErr
		}
		defer probeDev.Close()
		if !probeRep.WaylandWSIEnabled || !probeRep.SwapchainEnabled {
			return errors.New("Wayland WSI or swapchain unavailable on probe device")
		}
		return nil
	})
	if err != nil {
		if os.Getenv("AMBI_REQUIRE_VULKAN") != "1" && (errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, vulkannative.ErrUnsupported)) {
			t.Skipf("Vulkan unavailable: %v", err)
		}
		t.Fatalf("wayland.New failed: %v", err)
	}

	handler := &waylandE2EHandler{}
	readyCh := make(chan error, 1)
	runDone := make(chan error, 1)
	var (
		win      platform.Window
		sizer    platform.BufferSizer
		presCtrl platform.PresentationController
		target   platform.SurfaceTarget
	)
	go func() {
		runDone <- p.Run(func() {
			nw, winErr := p.NewWindow(platform.WindowOptions{
				Title: "ambi-gpu-wayland-3b", Width: w, Height: h, Resizable: true,
			}, handler)
			if winErr != nil {
				readyCh <- winErr
				p.Quit()
				return
			}
			var _ interface{ Close() } = nw
			bs, okBS := nw.(platform.BufferSizer)
			pc, okPC := nw.(platform.PresentationController)
			if !okBS || !okPC {
				nw.Close()
				readyCh <- errors.New("wayland window missing BufferSizer or PresentationController")
				p.Quit()
				return
			}
			handler.mu.Lock()
			handler.sizer = bs
			handler.mu.Unlock()
			win, sizer, presCtrl = nw, bs, pc
			target = nw.Target()
			readyCh <- nil
		})
	}()
	if err := <-readyCh; err != nil {
		<-runDone
		t.Fatalf("Wayland window setup failed: %v", err)
	}
	// Registered first so LIFO t.Cleanup runs Vulkan teardown before w.Close()/p.Quit().
	t.Cleanup(func() {
		p.Post(func() {
			if win != nil {
				win.Close()
			}
			p.Quit()
		})
		if runErr := <-runDone; runErr != nil {
			t.Errorf("wayland Run exited with error: %v", runErr)
		}
	})

	deadline := time.Now().Add(5 * time.Second)
	for {
		var configured bool
		var bw, bh int
		postWaylandUI(t, p, func() {
			bw, bh = sizer.BufferSize()
			handler.mu.Lock()
			configured = handler.resized
			handler.mu.Unlock()
		})
		if configured && bw > 0 && bh > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for Wayland initial configure (resized=%v buf=%dx%d)", configured, bw, bh)
		}
		time.Sleep(5 * time.Millisecond)
	}
	return p, win, sizer, presCtrl, target
}

func renderWaylandFrame(t *testing.T, p platform.Platform, presCtrl platform.PresentationController, s *Surface, sc *scene.Scene, f *fakeRaster, valid func() bool) (err error, beforeCalled bool) {
	t.Helper()
	pf := waitWaylandPreparedFrame(t, p, presCtrl)
	tf := &trackingPresentFrame{inner: pf}
	s.SetNextPresentation(tf)
	if valid != nil {
		s.SetNextValidator(valid)
	}
	err = s.Render(sc, f)
	presented := err == nil
	postWaylandUI(t, p, func() {
		presCtrl.CompletePresent(pf, presented)
	})
	return err, tf.called.Load()
}

func buildWaylandTestScene(w, h int) (*fakeRaster, scene.Scene) {
	f := newFakeRaster()
	f.solid(1, 8, 8, 255)
	var sc scene.Scene
	sc.Reset(w, h, black)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 30, H: 20}, Fill: red, Radii: scene.UniformRadii(4)})
	sc.AddGlyph(scene.Glyph{Key: key(1), X: 10, Y: 30, Color: white})
	return f, sc
}

func runWaylandFIFOChild(t *testing.T) {
	t.Helper()
	p, _, sizer, presCtrl, target := openTestWaylandWindow(t, false, 64, 48)
	dev, rep, err := vulkannative.OpenWithOptions(vulkannative.OpenOptions{
		CompatibleSurface:       &target,
		SuppressDiagnosticPrint: true,
		MaxInFlight:             2,
	})
	if err != nil {
		t.Fatalf("child OpenWithOptions failed: %v", err)
	}
	if !rep.WaylandWSIEnabled || !rep.SwapchainEnabled {
		dev.Close()
		t.Fatalf("child expected Wayland WSI enabled, rep=%+v", rep)
	}
	c, err := newContext(dev, dev, NewAbandonedQuota())
	if err != nil {
		dev.Close()
		t.Fatalf("child newContext failed: %v", err)
	}
	t.Cleanup(c.Close)
	s, err := c.NewSurface(target)
	if err != nil {
		t.Fatalf("child NewSurface failed: %v", err)
	}
	t.Cleanup(s.Close)

	var bw, bh int
	postWaylandUI(t, p, func() { bw, bh = sizer.BufferSize() })
	if err := s.Configure(bw, bh); err != nil {
		t.Fatalf("child Configure(%dx%d) failed: %v", bw, bh, err)
	}
	f, sc := buildWaylandTestScene(bw, bh)
	presented := 0
	for range 6 {
		err, _ := renderWaylandFrame(t, p, presCtrl, s, &sc, f, nil)
		switch {
		case err == nil:
			presented++
		case !errors.Is(err, ErrSkipped):
			t.Fatalf("child Render failed: %v", err)
		}
	}
	if presented == 0 {
		t.Fatal("child expected at least one presented frame")
	}
	s.Close()
	c.Close()
	if os.Getenv("AMBI_VK_VALIDATION") == "1" {
		enabled, syncVal, errs, warns, detail := dev.ValidationSummary()
		if !enabled || !syncVal || errs != 0 || warns != 0 {
			t.Fatalf("child validation failed: enabled=%v syncVal=%v errs=%d warns=%d detail=%s", enabled, syncVal, errs, warns, detail)
		}
	}
}

func TestVulkanSurfaceWaylandEndToEnd(t *testing.T) {
	if os.Getenv("AMBI_VULKAN_WAYLAND_FIFO_CHILD") == "1" {
		runWaylandFIFOChild(t)
		return
	}

	p, win, sizer, presCtrl, target := openTestWaylandWindow(t, true, 64, 48)
	dev, rep, err := vulkannative.OpenWithOptions(vulkannative.OpenOptions{
		CompatibleSurface:       &target,
		SuppressDiagnosticPrint: true,
		MaxInFlight:             2,
	})
	if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, vulkannative.ErrUnsupported) {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" {
			t.Fatalf("AMBI_REQUIRE_VULKAN=1 but open failed: %v", err)
		}
		t.Skipf("Vulkan unavailable: %v", err)
	}
	if err != nil {
		t.Fatalf("vulkannative.OpenWithOptions failed: %v", err)
	}
	if !rep.WaylandWSIEnabled || !rep.SwapchainEnabled {
		dev.Close()
		t.Fatalf("expected Wayland WSI enabled, rep=%+v", rep)
	}

	c, err := newContext(dev, dev, NewAbandonedQuota())
	if err != nil {
		dev.Close()
		t.Fatalf("newContext(vulkan) failed: %v", err)
	}
	t.Cleanup(c.Close)
	s, err := c.NewSurface(target)
	if err != nil {
		t.Fatalf("NewSurface(Wayland) failed: %v", err)
	}
	t.Cleanup(s.Close)

	var initW, initH int
	postWaylandUI(t, p, func() { initW, initH = sizer.BufferSize() })
	if err := s.Configure(initW, initH); err != nil {
		t.Fatalf("Configure(%dx%d) failed: %v", initW, initH, err)
	}
	f, sc := buildWaylandTestScene(initW, initH)

	presented := 0
	for range 5 {
		rErr, beforeCalled := renderWaylandFrame(t, p, presCtrl, s, &sc, f, nil)
		switch {
		case rErr == nil:
			if !beforeCalled {
				t.Fatal("BeforePresent was not invoked on presented frame")
			}
			presented++
		case !errors.Is(rErr, ErrSkipped):
			t.Fatalf("Render failed: %v", rErr)
		}
	}
	if presented == 0 {
		t.Fatal("expected at least one presented frame")
	}

	// SetNextValidator Path A: revoke before acquire; CompletePresent(pf, false) balances inFlightPresents.
	pathACalls := 0
	errA, beforeA := renderWaylandFrame(t, p, presCtrl, s, &sc, f, func() bool {
		pathACalls++
		return false
	})
	if !errors.Is(errA, ErrRevoked) || beforeA || pathACalls != 1 {
		t.Fatalf("Path A mismatch: err=%v beforeCalled=%v calls=%d", errA, beforeA, pathACalls)
	}

	// SetNextValidator Path B: revoke after Submit and before BeforePresent; CompletePresent(pf, false) balances.
	pathBCalls := 0
	errB, beforeB := renderWaylandFrame(t, p, presCtrl, s, &sc, f, func() bool {
		pathBCalls++
		return pathBCalls < 3
	})
	if !errors.Is(errB, ErrRevoked) || beforeB || pathBCalls != 3 {
		t.Fatalf("Path B mismatch: err=%v beforeCalled=%v calls=%d", errB, beforeB, pathBCalls)
	}
	// Verify recovery after Path B revocation.
	recovered := false
	for range 5 {
		rErr, beforeCalled := renderWaylandFrame(t, p, presCtrl, s, &sc, f, nil)
		if rErr == nil && beforeCalled {
			recovered = true
			break
		}
		if rErr != nil && !errors.Is(rErr, ErrSkipped) {
			t.Fatalf("Render recovery after Path B failed: %v", rErr)
		}
	}
	if !recovered {
		t.Fatal("did not present recovered frame after Path B ErrRevoked")
	}

	// Resize via SetSize and render with the updated BufferSize.
	postWaylandUI(t, p, func() {
		if rs, ok := win.(interface{ SetSize(float32, float32) }); ok {
			rs.SetSize(96, 72)
		}
	})
	var newW, newH int
	deadline := time.Now().Add(2 * time.Second)
	for {
		postWaylandUI(t, p, func() { newW, newH = sizer.BufferSize() })
		if (newW != initW || newH != initH) && newW > 0 && newH > 0 {
			break
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := s.Configure(newW, newH); err != nil {
		t.Fatalf("Configure resize(%dx%d) failed: %v", newW, newH, err)
	}
	fResized, scResized := buildWaylandTestScene(newW, newH)
	afterResize := false
	for range 5 {
		rErr, beforeCalled := renderWaylandFrame(t, p, presCtrl, s, &scResized, fResized, nil)
		if rErr == nil && beforeCalled {
			afterResize = true
			break
		}
		if rErr != nil && !errors.Is(rErr, ErrSkipped) {
			t.Fatalf("Render after resize failed: %v", rErr)
		}
	}
	if !afterResize {
		t.Fatal("no frame presented after resize")
	}

	// Exercise gpu.Surface.ConfigureColor(RGBA16Float, ExtendedLinearSRGB) end-to-end linear-light rendering and switch back to sRGB.
	origFmt := s.Format()
	if hdrErr := s.ConfigureColor(webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB); hdrErr == nil {
		if s.Format() != webgpu.TextureFormatRGBA16Float || s.ColorSpace() != webgpu.SurfaceColorSpaceExtendedLinearSRGB {
			t.Fatalf("Surface HDR state mismatch: format=%v colorSpace=%v", s.Format(), s.ColorSpace())
		}
		presentedHDR := false
		for range 5 {
			rErr, beforeCalled := renderWaylandFrame(t, p, presCtrl, s, &scResized, fResized, nil)
			if rErr == nil && beforeCalled {
				presentedHDR = true
				break
			}
			if rErr != nil && !errors.Is(rErr, ErrSkipped) {
				t.Fatalf("Render(HDR16F) failed: %v", rErr)
			}
		}
		if !presentedHDR {
			t.Fatal("no frame presented in RGBA16Float/ExtendedLinearSRGB")
		}
		if err := s.ConfigureColor(origFmt, webgpu.SurfaceColorSpaceSRGB); err != nil {
			t.Fatalf("ConfigureColor(back to sRGB) failed: %v", err)
		}
		if s.Format() != origFmt || s.ColorSpace() != webgpu.SurfaceColorSpaceSRGB {
			t.Fatalf("Surface sRGB restore mismatch: format=%v colorSpace=%v", s.Format(), s.ColorSpace())
		}
		presentedBack := false
		for range 5 {
			rErr, beforeCalled := renderWaylandFrame(t, p, presCtrl, s, &scResized, fResized, nil)
			if rErr == nil && beforeCalled {
				presentedBack = true
				break
			}
			if rErr != nil && !errors.Is(rErr, ErrSkipped) {
				t.Fatalf("Render(restored sRGB) failed: %v", rErr)
			}
		}
		if !presentedBack {
			t.Fatal("no frame presented after switching back from HDR16F to sRGB")
		}
	} else {
		if os.Getenv("AMBI_REQUIRE_VK_HDR") == "1" {
			t.Fatalf("ConfigureColor(RGBA16Float, ExtendedLinearSRGB) failed with AMBI_REQUIRE_VK_HDR=1: %v", hdrErr)
		}
		if !errors.Is(hdrErr, ErrUnsupportedSurfaceColor) && !errors.Is(hdrErr, webgpu.ErrSurfaceConfigRejected) {
			t.Fatalf("ConfigureColor(HDR16F) unexpected error: %v", hdrErr)
		}
		if s.Format() != origFmt || s.ColorSpace() != webgpu.SurfaceColorSpaceSRGB {
			t.Fatalf("rejected HDR16F mutated Surface state: format=%v colorSpace=%v", s.Format(), s.ColorSpace())
		}
	}

	if err := c.DeviceError(); err != nil {
		t.Fatalf("unexpected device error: %v", err)
	}
	if maps, err := os.ReadFile("/proc/self/maps"); err == nil && strings.Contains(string(maps), "libwgpu_native.so") {
		t.Fatal("libwgpu_native.so unexpectedly loaded in native Vulkan Wayland surface test")
	}

	if err := dev.DestroyForTest(); err != nil {
		t.Fatalf("DestroyForTest failed: %v", err)
	}
	errLost, _ := renderWaylandFrame(t, p, presCtrl, s, &scResized, fResized, nil)
	if st, ok := webgpu.StageOf(errLost); !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("Render after DestroyForTest = (stage=%v ok=%v err=%v), want StageDeviceLost", st, ok, errLost)
	}

	s.Close()
	c.Close()
	if os.Getenv("AMBI_VK_VALIDATION") == "1" {
		enabled, syncVal, errs, warns, detail := dev.ValidationSummary()
		if !enabled || !syncVal || errs != 0 || warns != 0 {
			t.Fatalf("validation failed: enabled=%v syncVal=%v errs=%d warns=%d detail=%s", enabled, syncVal, errs, warns, detail)
		}
	}

	// Child self-test capturing WAYLAND_DEBUG=client stderr for wp_fifo_v1 protocol lines.
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.v", "-test.run=^TestVulkanSurfaceWaylandEndToEnd$")
	cmd.Env = append(os.Environ(), "AMBI_VULKAN_WAYLAND_FIFO_CHILD=1", "WAYLAND_DEBUG=client")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("FIFO child failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	outText := stdout.String()
	if strings.Contains(outText, "--- SKIP") || strings.Contains(outText, "warning: no tests to run") {
		t.Fatalf("FIFO child skipped or ran no tests:\nstdout:\n%s\nstderr:\n%s", outText, stderr.String())
	}
	proto := stderr.String()
	for _, pat := range []string{
		`\{mesa [^}]+\}.*wp_fifo_manager_v1#[0-9]+\.get_fifo\(`,
		`\{mesa [^}]+\}.*wp_fifo_v1#[0-9]+\.set_barrier\(`,
		`\{mesa [^}]+\}.*wp_fifo_v1#[0-9]+\.wait_barrier\(`,
	} {
		if !regexp.MustCompile(pat).MatchString(proto) {
			t.Fatalf("FIFO child stderr missing pattern %s\nstderr:\n%s\nstdout:\n%s", pat, proto, outText)
		}
	}
}
