//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"encoding/binary"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

var (
	user32TestDLL        = windows.NewLazySystemDLL("user32.dll")
	procRegisterClassExW = user32TestDLL.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32TestDLL.NewProc("CreateWindowExW")
	procDefWindowProcW   = user32TestDLL.NewProc("DefWindowProcW")
	procDestroyWindow    = user32TestDLL.NewProc("DestroyWindow")
	procSetWindowPos     = user32TestDLL.NewProc("SetWindowPos")
	procPeekMessageW     = user32TestDLL.NewProc("PeekMessageW")
	procTranslateMessage = user32TestDLL.NewProc("TranslateMessage")
	procDispatchMessageW = user32TestDLL.NewProc("DispatchMessageW")
	procCreateMenu       = user32TestDLL.NewProc("CreateMenu")
	procAppendMenuW      = user32TestDLL.NewProc("AppendMenuW")
	procDestroyMenu      = user32TestDLL.NewProc("DestroyMenu")
	procGetDpiForWindow  = user32TestDLL.NewProc("GetDpiForWindow")
	procGetClientRect    = user32TestDLL.NewProc("GetClientRect")
	procSendMessageW     = user32TestDLL.NewProc("SendMessageW")
	procGetModuleHandleW = kernel32TestDLL.NewProc("GetModuleHandleW")
	procRtlMoveMemory    = kernel32TestDLL.NewProc("RtlMoveMemory")

	realWinClassOnce     sync.Once
	realWinClassName     = windows.StringToUTF16Ptr("AmbiD3D11Stage3ATest")
	realWinClassErr      error
	realWinWndProc       uintptr
	swapchainEverCreated atomic.Bool
)

const (
	testWMDpiChanged       uint32  = 0x02E0
	testWSOverlappedWindow uint32  = 0x00CF0000
	testWSPopup            uint32  = 0x80000000
	testWSChild            uint32  = 0x40000000
	testWSVisible          uint32  = 0x10000000
	testWSExNoActivate     uint32  = 0x08000000
	testSWPNoMove          uintptr = 0x0002
	testSWPNoZOrder        uintptr = 0x0004
	testSWPNoActivate      uintptr = 0x0010
	testPMRemove           uintptr = 0x0001
	testMFString           uintptr = 0x0000
	testMaxPumpMessages            = 512
)

type testWndClassExW struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   uintptr
	icon       uintptr
	cursor     uintptr
	background uintptr
	menuName   *uint16
	className  *uint16
	iconSmall  uintptr
}

type testWinMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
	private uint32
}

type testWinRect struct {
	left, top, right, bottom int32
}

type testRealWindow struct {
	hwnd uintptr
	menu uintptr
}

func testRealWindowProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	if uint32(msg) == testWMDpiChanged && lParam != 0 {
		var rc testWinRect
		_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&rc)), lParam, unsafe.Sizeof(rc))
		_, _, _ = procSetWindowPos.Call(
			hwnd, 0,
			uintptr(rc.left), uintptr(rc.top),
			uintptr(rc.right-rc.left), uintptr(rc.bottom-rc.top),
			testSWPNoZOrder|testSWPNoActivate,
		)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}

func ensureRealWindowClass(t *testing.T) uintptr {
	t.Helper()
	inst, _, _ := procGetModuleHandleW.Call(0)
	realWinClassOnce.Do(func() {
		realWinWndProc = windows.NewCallback(testRealWindowProc)
		wc := testWndClassExW{
			wndProc:   realWinWndProc,
			instance:  inst,
			className: realWinClassName,
		}
		wc.size = uint32(unsafe.Sizeof(wc))
		if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			realWinClassErr = err
		}
	})
	if realWinClassErr != nil {
		t.Fatalf("RegisterClassExW: %v", realWinClassErr)
	}
	return inst
}

func newRealTestWindow(t *testing.T, w, h int, withMenu bool) (*testRealWindow, platform.SurfaceTarget) {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	inst := ensureRealWindowClass(t)
	var menu uintptr
	style := testWSPopup | testWSVisible
	exStyle := testWSExNoActivate
	if withMenu {
		menu, _, _ = procCreateMenu.Call()
		if menu == 0 {
			t.Fatal("CreateMenu failed")
		}
		label := windows.StringToUTF16Ptr("File")
		r, _, err := procAppendMenuW.Call(menu, testMFString, 1, uintptr(unsafe.Pointer(label)))
		if r == 0 {
			_, _, _ = procDestroyMenu.Call(menu)
			t.Fatalf("AppendMenuW: %v", err)
		}
		style = testWSOverlappedWindow | testWSVisible
		exStyle = 0
	}
	hwnd, _, err := procCreateWindowExW.Call(
		uintptr(exStyle),
		uintptr(unsafe.Pointer(realWinClassName)),
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("ambi-d3d11-stage3a"))),
		uintptr(style),
		0, 0, uintptr(w), uintptr(h),
		0, menu, inst, 0,
	)
	if hwnd == 0 {
		if menu != 0 {
			_, _, _ = procDestroyMenu.Call(menu)
		}
		t.Fatalf("CreateWindowExW: %v", err)
	}
	win := &testRealWindow{hwnd: hwnd, menu: menu}
	t.Cleanup(func() {
		win.destroy()
	})
	win.pump()
	return win, platform.SurfaceTarget{
		Kind:          platform.SurfaceWin32,
		Win32Instance: inst,
		Win32Window:   hwnd,
	}
}

func (w *testRealWindow) destroy() {
	if w.hwnd != 0 {
		_, _, _ = procDestroyWindow.Call(w.hwnd)
		w.hwnd = 0
	}
	// DestroyWindow destroys any attached menu automatically; only free detached menus.
	w.menu = 0
}

func (w *testRealWindow) pump() {
	var m testWinMsg
	for range testMaxPumpMessages {
		if r, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, testPMRemove); r == 0 {
			return
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (w *testRealWindow) resize(width, height int) {
	_, _, _ = procSetWindowPos.Call(w.hwnd, 0, 0, 0, uintptr(width), uintptr(height), testSWPNoMove|testSWPNoZOrder|testSWPNoActivate)
	w.pump()
}

func (w *testRealWindow) clientSize() (uint32, uint32) {
	var rc testWinRect
	_, _, _ = procGetClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&rc)))
	cw, ch := rc.right-rc.left, rc.bottom-rc.top
	if cw <= 0 || ch <= 0 {
		return 64, 64
	}
	return uint32(cw), uint32(ch)
}

func (w *testRealWindow) dpi() uint32 {
	if err := procGetDpiForWindow.Find(); err != nil {
		return 96
	}
	d, _, _ := procGetDpiForWindow.Call(w.hwnd)
	if d == 0 {
		return 96
	}
	return uint32(d)
}

type moduleEnumFn func(proc windows.Handle, mods *windows.Handle, cb uint32, needed *uint32) error
type moduleNameFn func(proc, mod windows.Handle, buf *uint16, size uint32) error

func loadedRuntimeDLLsWith(initCap int, enumFn moduleEnumFn, nameFn moduleNameFn) (map[string]bool, error) {
	if initCap < 1 {
		initCap = 1
	}
	proc := windows.CurrentProcess()
	mods := make([]windows.Handle, initCap)
	var needed uint32
	ptrSize := uint32(unsafe.Sizeof(mods[0]))
	for range 8 {
		cb := uint32(len(mods)) * ptrSize
		if err := enumFn(proc, &mods[0], cb, &needed); err != nil {
			return nil, fmt.Errorf("EnumProcessModules: %w", err)
		}
		if needed <= cb {
			break
		}
		nextLen := int(needed/ptrSize) + 64
		if nextLen <= len(mods) {
			nextLen = len(mods) * 2
		}
		mods = make([]windows.Handle, nextLen)
	}
	if needed > uint32(len(mods))*ptrSize {
		return nil, fmt.Errorf("EnumProcessModules buffer remained too small (needed=%d cap=%d)", needed, uint32(len(mods))*ptrSize)
	}
	count := int(needed / ptrSize)
	out := make(map[string]bool, count)
	var nameBuf [260]uint16
	for i := range count {
		if err := nameFn(proc, mods[i], &nameBuf[0], uint32(len(nameBuf))); err != nil {
			return nil, fmt.Errorf("GetModuleBaseName(%#x): %w", mods[i], err)
		}
		out[strings.ToLower(windows.UTF16ToString(nameBuf[:]))] = true
	}
	return out, nil
}

func loadedRuntimeDLLs(t *testing.T) map[string]bool {
	t.Helper()
	mods, err := loadedRuntimeDLLsWith(512, windows.EnumProcessModules, windows.GetModuleBaseName)
	if err != nil {
		t.Fatal(err)
	}
	return mods
}

// assertNoForbiddenPreSwapchainDLLs verifies that Open and CreateSurface do not
// load dcomp.dll, d3dcompiler_47.dll, or wgpu_native.dll (only strict before the
// process creates its first Flip-Model swapchain, keeping -count=2 idempotent).
func assertNoForbiddenPreSwapchainDLLs(t *testing.T, stage string) {
	t.Helper()
	mods := loadedRuntimeDLLs(t)
	banned := []string{"d3dcompiler_47.dll", "wgpu_native.dll"}
	if !swapchainEverCreated.Load() {
		banned = append([]string{"dcomp.dll"}, banned...)
	}
	for _, name := range banned {
		if mods[name] {
			t.Fatalf("forbidden runtime DLL loaded at %s: %s", stage, name)
		}
	}
}

// assertNoForbiddenPostSwapchainDLLs enforces zero d3dcompiler_47.dll and zero
// wgpu_native.dll after CreateSwapChainForHwnd. Windows 11 Build 26300's
// dxgi.dll implicitly loads system dcomp.dll for Flip-Model presentation (D4565 W3-1-A).
func assertNoForbiddenPostSwapchainDLLs(t *testing.T) {
	t.Helper()
	mods := loadedRuntimeDLLs(t)
	for _, name := range []string{"d3dcompiler_47.dll", "wgpu_native.dll"} {
		if mods[name] {
			t.Fatalf("forbidden runtime DLL loaded after ConfigureSurface: %s", name)
		}
	}
}

func TestLoadedRuntimeDLLsHelper(t *testing.T) {
	// Verify dynamic buffer resize retry when initial capacity is too small.
	mods, err := loadedRuntimeDLLsWith(1, windows.EnumProcessModules, windows.GetModuleBaseName)
	if err != nil || len(mods) == 0 {
		t.Fatalf("expected resized EnumProcessModules success, got len=%d err=%v", len(mods), err)
	}
	// Verify EnumProcessModules failure returns error (fail-closed).
	if _, err := loadedRuntimeDLLsWith(8, func(windows.Handle, *windows.Handle, uint32, *uint32) error {
		return windows.ERROR_ACCESS_DENIED
	}, windows.GetModuleBaseName); err == nil {
		t.Fatal("expected error when EnumProcessModules fails")
	}
	// Verify GetModuleBaseName failure returns error (fail-closed).
	if _, err := loadedRuntimeDLLsWith(8, func(_ windows.Handle, out *windows.Handle, _ uint32, needed *uint32) error {
		*out = 1
		*needed = uint32(unsafe.Sizeof(windows.Handle(0)))
		return nil
	}, func(windows.Handle, windows.Handle, *uint16, uint32) error {
		return windows.ERROR_INVALID_HANDLE
	}); err == nil {
		t.Fatal("expected error when GetModuleBaseName fails")
	}
}

func clearAndPresentFrame(t *testing.T, dev *Device, surf webgpu.Surface, r, g, b float64) webgpu.SurfaceStatus {
	t.Helper()
	tex, st := dev.CurrentTexture(surf)
	if st != webgpu.SurfaceStatusOptimal || tex == 0 {
		t.Fatalf("CurrentTexture = (%d, %v), want Optimal", tex, st)
	}
	view := dev.CreateTextureView(tex)
	if view == 0 {
		t.Fatalf("CreateTextureView failed: %v", dev.Fault())
	}
	enc := dev.CreateCommandEncoder()
	pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           view,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     webgpu.Color{Red: r, Green: g, Blue: b, Alpha: 1},
		},
	})
	dev.EndRenderPass(pass)
	cmd := dev.Finish(enc)
	dev.Submit(cmd)
	dev.ReleaseCommandBuffer(cmd)
	if ferr := dev.Fault(); ferr != nil {
		t.Fatalf("unexpected device fault before Present: %v", ferr)
	}
	pst := dev.Present(surf)
	dev.ReleaseTextureView(view)
	return pst
}

func float16ToFloat32(bits uint16) float32 {
	sign := 1.0
	if bits&0x8000 != 0 {
		sign = -1
	}
	exponent := (bits >> 10) & 0x1f
	fraction := bits & 0x03ff
	switch exponent {
	case 0:
		return float32(sign * math.Ldexp(float64(fraction), -24))
	case 0x1f:
		if fraction != 0 {
			return float32(math.NaN())
		}
		return float32(sign * math.Inf(1))
	default:
		return float32(sign * math.Ldexp(float64(0x0400|fraction), int(exponent)-25))
	}
}

func TestD3D11RealWindowScRGBRoundTripReadbackAndHandleLeak(t *testing.T) {
	win, target := newRealTestWindow(t, 64, 64, false)
	dev, report, err := OpenWithOptions(OpenOptions{
		MaxInFlight: 2, ForceSoftware: true, SuppressDiagnosticPrint: true,
	})
	if err != nil {
		t.Fatalf("OpenWithOptions(WARP): %v", err)
	}
	t.Cleanup(dev.Close)
	if !report.UsedWARP {
		t.Fatal("scRGB real-window test requires the WARP device")
	}
	surf, err := dev.CreateSurface(target)
	if err != nil {
		t.Fatalf("CreateSurface: %v", err)
	}
	t.Cleanup(func() { dev.ReleaseSurface(surf) })
	caps := dev.SurfaceCapabilities(surf)
	if !slices.Contains(caps.Formats, webgpu.TextureFormatRGBA16Float) ||
		!slices.Contains(caps.ColorSpaces, webgpu.SurfaceColorSpaceExtendedLinearSRGB) {
		t.Fatalf("real WARP surface lacks scRGB capabilities: %+v", caps)
	}

	cw, ch := win.clientSize()
	hdr := defaultSurfaceCfg(cw, ch)
	hdr.Format = webgpu.TextureFormatRGBA16Float
	hdr.ColorSpace = webgpu.SurfaceColorSpaceExtendedLinearSRGB
	hdr.Usage = webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource
	sdr := hdr
	sdr.Format = webgpu.TextureFormatBGRA8Unorm
	sdr.ColorSpace = webgpu.SurfaceColorSpaceSRGB
	swapchainEverCreated.Store(true)
	if err := dev.ConfigureSurfaceColor(surf, hdr); err != nil {
		t.Fatalf("ConfigureSurfaceColor(scRGB): %v", err)
	}

	const bytesPerRow = 256
	readback := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination,
		Size:  bytesPerRow,
	})
	if readback == 0 {
		t.Fatalf("CreateBuffer(readback): %v", dev.Fault())
	}
	tex, status := dev.CurrentTexture(surf)
	if status != webgpu.SurfaceStatusOptimal || tex == 0 {
		t.Fatalf("CurrentTexture(scRGB) = (%d, %v)", tex, status)
	}
	view := dev.CreateTextureView(tex)
	if view == 0 {
		t.Fatalf("CreateTextureView(scRGB): %v", dev.Fault())
	}
	enc := dev.CreateCommandEncoder()
	pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           view,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     webgpu.Color{Red: 1.5, Green: 0.5, Blue: 0.25, Alpha: 1},
		},
	})
	dev.EndRenderPass(pass)
	dev.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: readback, Layout: webgpu.TextureDataLayout{BytesPerRow: bytesPerRow, RowsPerImage: 1}},
		webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	cmd := dev.Finish(enc)
	if cmd == 0 {
		t.Fatalf("Finish(scRGB clear+copy): %v", dev.Fault())
	}
	dev.Submit(cmd)
	dev.ReleaseCommandBuffer(cmd)
	var pixel []byte
	dev.MapRead(readback, 0, 8, func(data []byte, err error) {
		if err != nil {
			t.Fatalf("MapRead(scRGB): %v", err)
		}
		pixel = append([]byte(nil), data...)
	})
	if len(pixel) != 8 {
		t.Fatalf("scRGB readback length = %d, want 8", len(pixel))
	}
	want := [4]float64{1.5, 0.5, 0.25, 1}
	for channel, expected := range want {
		bits := binary.LittleEndian.Uint16(pixel[channel*2:])
		got := float64(float16ToFloat32(bits))
		if math.Abs(got-expected) > 0.001 {
			t.Fatalf("pixel(0,0) channel %d = %g (FP16 %#04x), want %g", channel, got, bits, expected)
		}
	}
	if status := dev.Present(surf); status != webgpu.SurfaceStatusOptimal {
		t.Fatalf("Present(scRGB) = %v", status)
	}
	dev.ReleaseTextureView(view)
	dev.ReleaseBuffer(readback)

	configs := [2]webgpu.SurfaceConfiguration{sdr, hdr}
	for range 2 {
		for _, cfg := range configs {
			if err := dev.ConfigureSurfaceColor(surf, cfg); err != nil {
				t.Fatalf("warmup ConfigureSurfaceColor(%v): %v", cfg.Format, err)
			}
			if status := clearAndPresentFrame(t, dev, surf, 0.5, 0.25, 1.5); status != webgpu.SurfaceStatusOptimal {
				t.Fatalf("warmup Present(%v) = %v", cfg.Format, status)
			}
		}
	}
	dev.WaitIdle()
	win.pump()
	before := getProcessHandleCount(t)
	var handlesAt10 uint32
	const rounds = 40
	for round := range rounds {
		for _, cfg := range configs {
			if err := dev.ConfigureSurfaceColor(surf, cfg); err != nil {
				t.Fatalf("round %d ConfigureSurfaceColor(%v): %v", round, cfg.Format, err)
			}
			if status := clearAndPresentFrame(t, dev, surf, 0.5, 0.25, 1.5); status != webgpu.SurfaceStatusOptimal {
				t.Fatalf("round %d Present(%v) = %v", round, cfg.Format, status)
			}
			if fault := dev.Fault(); fault != nil {
				t.Fatalf("round %d device fault: %v", round, fault)
			}
		}
		win.pump()
		if (round+1)%10 == 0 {
			dev.WaitIdle()
			win.pump()
			count := getProcessHandleCount(t)
			if round+1 == 10 {
				handlesAt10 = count
			}
			t.Logf("scRGB round %d/%d: osHandles=%d", round+1, rounds, count)
		}
	}
	dev.WaitIdle()
	win.pump()
	after := getProcessHandleCount(t)
	slopeDelta := int64(after) - int64(handlesAt10)
	t.Logf("scRGB handle count: before=%d at10=%d after=%d slope(10->40)=%d", before, handlesAt10, after, slopeDelta)
	if slopeDelta > 4 {
		t.Fatalf("possible scRGB swapchain handle leak: at10=%d after=%d slope=%d", handlesAt10, after, slopeDelta)
	}
}

func TestD3D11SurfaceRealWindowFullMatrix(t *testing.T) {
	t.Run("single_window_resize_skip_present_and_dll_audit", func(t *testing.T) {
		win, target := newRealTestWindow(t, 128, 96, false)
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, nil)
		assertNoForbiddenPreSwapchainDLLs(t, "after Open")
		surf, err := dev.CreateSurface(target)
		if err != nil {
			t.Fatalf("CreateSurface: %v", err)
		}
		assertNoForbiddenPreSwapchainDLLs(t, "after CreateSurface")
		caps := dev.SurfaceCapabilities(surf)
		if len(caps.Formats) == 0 {
			t.Fatal("SurfaceCapabilities returned empty Formats")
		}
		cw, ch := win.clientSize()
		swapchainEverCreated.Store(true)
		dev.ConfigureSurface(surf, defaultSurfaceCfg(cw, ch))
		postMods := loadedRuntimeDLLs(t)
		t.Logf("after ConfigureSurface: dcomp.dll=%v d3dcompiler_47.dll=%v wgpu_native.dll=%v",
			postMods["dcomp.dll"], postMods["d3dcompiler_47.dll"], postMods["wgpu_native.dll"])
		assertNoForbiddenPostSwapchainDLLs(t)
		if ferr := dev.Fault(); ferr != nil {
			t.Fatalf("ConfigureSurface fault: %v", ferr)
		}
		for i := range 3 {
			if st := clearAndPresentFrame(t, dev, surf, float64(i)*0.3, 0.4, 0.7); st != webgpu.SurfaceStatusOptimal {
				t.Fatalf("frame %d Present = %v, want Optimal", i, st)
			}
			win.pump()
		}
		// Skip Present and recover cleanly on the next frame.
		tx, st := dev.CurrentTexture(surf)
		if st != webgpu.SurfaceStatusOptimal || tx == 0 {
			t.Fatalf("skip-present CurrentTexture = (%d, %v)", tx, st)
		}
		dev.ReleaseTexture(tx)
		if st := clearAndPresentFrame(t, dev, surf, 0.1, 0.8, 0.2); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("post-skip Present = %v, want Optimal", st)
		}
		// Resize window and confirm ResizeBuffers recovery.
		win.resize(192, 144)
		cw, ch = win.clientSize()
		dev.ConfigureSurface(surf, defaultSurfaceCfg(cw, ch))
		if st := clearAndPresentFrame(t, dev, surf, 0.9, 0.2, 0.1); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("post-resize Present = %v, want Optimal", st)
		}
		t.Logf("single window PASS: arch=%s dpi=%d size=%dx%d", runtime.GOARCH, win.dpi(), cw, ch)
		dev.ReleaseSurface(surf)
		dev.Close()
		assertNoForbiddenPostSwapchainDLLs(t)
	})

	t.Run("dual_window_destroy_one_isolates_fault", func(t *testing.T) {
		win1, target1 := newRealTestWindow(t, 96, 96, false)
		win2, target2 := newRealTestWindow(t, 96, 96, false)
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, nil)
		s1, err := dev.CreateSurface(target1)
		if err != nil {
			t.Fatalf("CreateSurface(1): %v", err)
		}
		s2, err := dev.CreateSurface(target2)
		if err != nil {
			t.Fatalf("CreateSurface(2): %v", err)
		}
		dev.ConfigureSurface(s1, defaultSurfaceCfg(96, 96))
		dev.ConfigureSurface(s2, defaultSurfaceCfg(96, 96))
		if st := clearAndPresentFrame(t, dev, s1, 1, 0, 0); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("s1 initial Present = %v", st)
		}
		if st := clearAndPresentFrame(t, dev, s2, 0, 1, 0); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("s2 initial Present = %v", st)
		}

		// Destroy HWND 1 while HWND 2 stays alive; force rebuild via Usage change to trigger CreateSwapChainForHwnd on dead HWND.
		win1.destroy()
		win2.pump()
		cfgDead := defaultSurfaceCfg(112, 112)
		cfgDead.Usage = webgpu.TextureUsageRenderAttachment
		dev.ConfigureSurface(s1, cfgDead)
		if dev.Fault() != nil || dev.DeviceLost() {
			t.Fatalf("destroyed HWND 1 poisoned shared Device: fault=%v lost=%v", dev.Fault(), dev.DeviceLost())
		}
		if _, st := dev.CurrentTexture(s1); st != webgpu.SurfaceStatusLost {
			t.Fatalf("destroyed HWND 1 CurrentTexture = %v, want Lost", st)
		}
		if st := clearAndPresentFrame(t, dev, s2, 0, 0, 1); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("healthy HWND 2 Present after HWND 1 destroyed = %v, want Optimal", st)
		}
		dev.ReleaseSurface(s1)
		dev.ReleaseSurface(s2)
		dev.Close()
		assertNoForbiddenPostSwapchainDLLs(t)
	})

	t.Run("hmenu_and_webview2_style_child_hwnd", func(t *testing.T) {
		win, target := newRealTestWindow(t, 240, 180, true)
		inst := ensureRealWindowClass(t)
		childHWND, _, err := procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(realWinClassName)),
			0,
			uintptr(testWSChild|testWSVisible),
			20, 20, 100, 60,
			win.hwnd, 0, inst, 0,
		)
		if childHWND == 0 {
			t.Fatalf("CreateWindowExW(child): %v", err)
		}
		t.Cleanup(func() { _, _, _ = procDestroyWindow.Call(childHWND) })
		win.pump()

		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, nil)
		surf, err := dev.CreateSurface(target)
		if err != nil {
			t.Fatalf("CreateSurface(HMENU): %v", err)
		}
		cw, ch := win.clientSize()
		dev.ConfigureSurface(surf, defaultSurfaceCfg(cw, ch))
		if st := clearAndPresentFrame(t, dev, surf, 0.2, 0.3, 0.8); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("HMENU+child initial Present = %v", st)
		}
		win.resize(300, 220)
		cw, ch = win.clientSize()
		dev.ConfigureSurface(surf, defaultSurfaceCfg(cw, ch))
		if st := clearAndPresentFrame(t, dev, surf, 0.8, 0.5, 0.2); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("HMENU+child resized Present = %v", st)
		}
		dev.ReleaseSurface(surf)
		dev.Close()
		assertNoForbiddenPostSwapchainDLLs(t)
	})

	t.Run("real_window_occluded_and_tdr_lost4_rebuild", func(t *testing.T) {
		win, target := newRealTestWindow(t, 128, 96, false)
		injectOcc := true
		injectLost := false
		occHook := &testRuntimeHooks{
			present1: func(sc1 uintptr, syncInterval, flags uint32, params *dxgiPresentParameters) uint32 {
				if injectLost {
					return dxgiErrorDeviceRemoved
				}
				if injectOcc {
					return dxgiStatusOccluded
				}
				return swapChain1Present1(sc1, syncInterval, flags, params)
			},
			getRemovedReason: func(_ uintptr) uint32 {
				return dxgiErrorDeviceHung
			},
		}
		dev1, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, occHook)
		s1, err := dev1.CreateSurface(target)
		if err != nil {
			t.Fatalf("CreateSurface(1): %v", err)
		}
		dev1.ConfigureSurface(s1, defaultSurfaceCfg(128, 96))
		if st := clearAndPresentFrame(t, dev1, s1, 0.1, 0.2, 0.3); st != webgpu.SurfaceStatusOccluded {
			t.Fatalf("expected Occluded, got %v", st)
		}
		if _, st := dev1.CurrentTexture(s1); st != webgpu.SurfaceStatusOccluded {
			t.Fatalf("expected DXGI_PRESENT_TEST Occluded, got %v", st)
		}
		injectOcc = false
		if st := clearAndPresentFrame(t, dev1, s1, 0.2, 0.6, 0.4); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("expected recovery from Occluded to Optimal, got %v", st)
		}

		// Simulate TDR lost:4 (DXGI_ERROR_DEVICE_REMOVED) on real swapchain Present.
		injectLost = true
		if st := clearAndPresentFrame(t, dev1, s1, 0.9, 0.1, 0.1); st != webgpu.SurfaceStatusLost {
			t.Fatalf("expected Lost on injected TDR, got %v", st)
		}
		if !dev1.DeviceLost() {
			t.Fatal("expected DeviceLost() after TDR")
		}
		if got := dev1.removedReason.Load(); got != dxgiErrorDeviceHung {
			t.Fatalf("removedReason = %#x, want %#x", got, dxgiErrorDeviceHung)
		}
		if stage, ok := webgpu.StageOf(dev1.Fault()); !ok || stage != webgpu.StageDeviceLost {
			t.Fatalf("Fault stage = (%v, %v), want StageDeviceLost (err=%v)", stage, ok, dev1.Fault())
		}
		if !strings.Contains(strings.ToLower(dev1.Fault().Error()), "0x887a0006") {
			t.Fatalf("Fault error missing removedReason hex: %v", dev1.Fault())
		}
		dev1.ReleaseSurface(s1)
		dev1.Close()

		// Rebuild a fresh Device and reattach a new SwapChain on the same HWND.
		dev2, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, nil)
		s2, err := dev2.CreateSurface(target)
		if err != nil {
			t.Fatalf("CreateSurface(rebuild): %v", err)
		}
		dev2.ConfigureSurface(s2, defaultSurfaceCfg(128, 96))
		if st := clearAndPresentFrame(t, dev2, s2, 0.0, 0.9, 0.3); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("post-TDR rebuild Present = %v, want Optimal", st)
		}
		win.pump()
		dev2.ReleaseSurface(s2)
		dev2.Close()
		assertNoForbiddenPostSwapchainDLLs(t)
	})

	t.Run("dpi_changed_reconfigure_and_present", func(t *testing.T) {
		win, target := newRealTestWindow(t, 128, 96, false)
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, nil)
		surf, err := dev.CreateSurface(target)
		if err != nil {
			t.Fatalf("CreateSurface: %v", err)
		}
		dev.ConfigureSurface(surf, defaultSurfaceCfg(128, 96))
		if st := clearAndPresentFrame(t, dev, surf, 0.2, 0.3, 0.4); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("initial Present = %v", st)
		}
		oldW, oldH := win.clientSize()
		if oldW != 128 || oldH != 96 {
			t.Fatalf("initial clientSize = %dx%d, want 128x96", oldW, oldH)
		}
		suggested := &testWinRect{left: 0, top: 0, right: 192, bottom: 144}
		wParam := uintptr((144 << 16) | 144)
		_, _, _ = procSendMessageW.Call(win.hwnd, uintptr(testWMDpiChanged), wParam, uintptr(unsafe.Pointer(suggested)))
		runtime.KeepAlive(suggested)
		win.pump()
		newW, newH := win.clientSize()
		if newW == oldW && newH == oldH {
			t.Fatalf("WM_DPICHANGED did not resize client area: remained %dx%d", newW, newH)
		}
		if newW != 192 || newH != 144 {
			t.Fatalf("post-WM_DPICHANGED clientSize = %dx%d, want 192x144", newW, newH)
		}
		dev.ConfigureSurface(surf, defaultSurfaceCfg(newW, newH))
		if st := clearAndPresentFrame(t, dev, surf, 0.4, 0.7, 0.2); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("post-WM_DPICHANGED Present = %v, want Optimal", st)
		}
		dev.ReleaseSurface(surf)
		dev.Close()
		assertNoForbiddenPostSwapchainDLLs(t)
	})

	t.Run("zero_handle_leak_across_swapchain_cycles", func(t *testing.T) {
		win, target := newRealTestWindow(t, 128, 96, false)
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, nil)
		// Warm up driver handle pools with two full create/render/resize/release cycles.
		for range 2 {
			warm, err := dev.CreateSurface(target)
			if err != nil {
				t.Fatalf("warm CreateSurface: %v", err)
			}
			dev.ConfigureSurface(warm, defaultSurfaceCfg(128, 96))
			_ = clearAndPresentFrame(t, dev, warm, 0.2, 0.2, 0.2)
			dev.ReleaseSurface(warm)
			dev.WaitIdle()
			win.pump()
		}

		before := getProcessHandleCount(t)
		var handlesAt10 uint32
		const cycles = 40
		for i := range cycles {
			s, err := dev.CreateSurface(target)
			if err != nil {
				t.Fatalf("cycle %d CreateSurface: %v", i, err)
			}
			dev.ConfigureSurface(s, defaultSurfaceCfg(128, 96))
			if st := clearAndPresentFrame(t, dev, s, 0.1, float64(i)/cycles, 0.5); st != webgpu.SurfaceStatusOptimal {
				t.Fatalf("cycle %d Present = %v", i, st)
			}
			dev.ConfigureSurface(s, defaultSurfaceCfg(160, 120))
			if st := clearAndPresentFrame(t, dev, s, 0.5, float64(i)/cycles, 0.1); st != webgpu.SurfaceStatusOptimal {
				t.Fatalf("cycle %d resized Present = %v", i, st)
			}
			dev.ReleaseSurface(s)
			win.pump()
			if (i+1)%10 == 0 {
				dev.WaitIdle()
				dev.mu.Lock()
				hc, dc := len(dev.handles), len(dev.inFlight.deferred)
				dev.mu.Unlock()
				osH := getProcessHandleCount(t)
				if i+1 == 10 {
					handlesAt10 = osH
				}
				t.Logf("cycle %d/%d: osHandles=%d devHandles=%d deferred=%d", i+1, cycles, osH, hc, dc)
			}
		}
		dev.WaitIdle()
		win.pump()
		after := getProcessHandleCount(t)
		dev.mu.Lock()
		finalHandles, finalDeferred := len(dev.handles), len(dev.inFlight.deferred)
		dev.mu.Unlock()
		slopeDelta := int64(after) - int64(handlesAt10)
		t.Logf("handle count across %d cycles: before=%d at10=%d after=%d slope(10->40)=%d totalDelta=%d devHandles=%d deferred=%d",
			cycles, before, handlesAt10, after, slopeDelta, int64(after)-int64(before), finalHandles, finalDeferred)
		if finalHandles != 0 || finalDeferred != 0 {
			t.Fatalf("residual device state after cycles: devHandles=%d deferred=%d", finalHandles, finalDeferred)
		}
		// Allow up to 4 transient DWM/WARP async pool handles observed as non-monotonic
		// jitter (e.g. 314->316->314->317); a real waitable/swapchain leak grows by >=40.
		if slopeDelta > 4 {
			t.Fatalf("%s", fmt.Sprintf("possible swapchain/waitable handle leak: at10=%d after=%d slope(10->40)=%d (>4)", handlesAt10, after, slopeDelta))
		}
		dev.Close()
		t.Logf("handle count after dev.Close(): %d", getProcessHandleCount(t))
		assertNoForbiddenPostSwapchainDLLs(t)
	})
}
