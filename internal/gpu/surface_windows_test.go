//go:build windows

package gpu

import (
	"errors"
	"runtime"
	"sync"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"golang.org/x/sys/windows"
)

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	registerClassEx  = user32.NewProc("RegisterClassExW")
	createWindowEx   = user32.NewProc("CreateWindowExW")
	defWindowProc    = user32.NewProc("DefWindowProcW")
	destroyWindow    = user32.NewProc("DestroyWindow")
	setWindowPos     = user32.NewProc("SetWindowPos")
	peekMessage      = user32.NewProc("PeekMessageW")
	translateMessage = user32.NewProc("TranslateMessage")
	dispatchMessage  = user32.NewProc("DispatchMessageW")
	getModuleHandle  = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")

	testClassOnce  sync.Once
	testClassName  = windows.StringToUTF16Ptr("AmbiGPUTest")
	testClassError error
)

// wndClassEx is WNDCLASSEXW.
type wndClassEx struct {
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

// msg is MSG.
type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
	private uint32
}

const (
	wsPopup         = 0x80000000
	wsVisible       = 0x10000000
	wsExNoActivate  = 0x08000000
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	pmRemove        = 0x0001
	maxPumpMessages = 1000
)

// win32Window is a borderless test window whose client area is the whole
// window.
type win32Window struct {
	hwnd uintptr
}

// newWin32Window shows a w×h window. The test goroutine stays on the
// creating thread until the window is destroyed: a window belongs to its
// thread, which must pump its messages and destroy it.
func newWin32Window(t *testing.T, w, h int) (*win32Window, platform.SurfaceTarget) {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	instance, _, _ := getModuleHandle.Call(0)
	testClassOnce.Do(func() {
		wc := wndClassEx{wndProc: defWindowProc.Addr(), instance: instance, className: testClassName}
		wc.size = uint32(unsafe.Sizeof(wc))
		if r, _, err := registerClassEx.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			testClassError = err
		}
	})
	if testClassError != nil {
		t.Fatalf("RegisterClassExW: %v", testClassError)
	}
	hwnd, _, err := createWindowEx.Call(wsExNoActivate, uintptr(unsafe.Pointer(testClassName)), 0,
		wsPopup|wsVisible, 0, 0, uintptr(w), uintptr(h), 0, 0, instance, 0)
	if hwnd == 0 {
		t.Fatalf("CreateWindowExW: %v", err)
	}
	// Release order: GPU objects (test cleanups registered later run first),
	// then the window, then the thread.
	t.Cleanup(func() { destroyWindow.Call(hwnd) })
	win := &win32Window{hwnd: hwnd}
	win.pump()
	return win, platform.SurfaceTarget{Kind: platform.SurfaceWin32, Win32Instance: instance, Win32Window: hwnd}
}

// pump handles the thread's pending window messages.
func (w *win32Window) pump() {
	var m msg
	for range maxPumpMessages {
		if r, _, _ := peekMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, pmRemove); r == 0 {
			return
		}
		translateMessage.Call(uintptr(unsafe.Pointer(&m)))
		dispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (w *win32Window) resize(width, height int) {
	setWindowPos.Call(w.hwnd, 0, 0, 0, uintptr(width), uintptr(height), swpNoMove|swpNoZOrder|swpNoActivate)
	w.pump()
}

func TestSurfaceWin32(t *testing.T) {
	win, target := newWin32Window(t, 64, 48)
	lib, err := wgpunative.Load()
	if err != nil {
		t.Skip(err)
	}
	device, err := wgpunative.Open(lib, &target)
	if errors.Is(err, webgpu.ErrNoAdapter) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewContext(device)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	s, err := c.NewSurface(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Configure(64, 48); err != nil {
		t.Fatal(err)
	}
	f := newFakeRaster()
	f.solid(1, 8, 8, 255)
	var sc scene.Scene
	sc.Reset(64, 48, black)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 30, H: 20}, Fill: red, Radii: scene.UniformRadii(4)})
	sc.AddGlyph(scene.Glyph{Key: key(1), X: 10, Y: 30, Color: white})
	presented := 0
	renderN := func(n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			switch err := s.Render(&sc, f); {
			case err == nil:
				presented++
			case !errors.Is(err, ErrSkipped):
				t.Fatalf("Render: %v", err)
			}
			win.pump()
		}
	}
	renderN(5)
	if presented == 0 {
		t.Fatal("no frame was presented")
	}
	// Resize the window: the swapchain may report suboptimal/outdated until
	// it is reconfigured; Render must recover without an error.
	win.resize(96, 80)
	renderN(3)
	if err := s.Configure(96, 80); err != nil {
		t.Fatal(err)
	}
	before := presented
	renderN(5)
	if presented == before {
		t.Fatal("no frame was presented after resize")
	}
	// Lost-surface recovery path: recreate from the same window.
	if err := s.recreate(nil); err != nil {
		t.Fatal(err)
	}
	renderN(2)
	if err := c.DeviceError(); err != nil {
		t.Fatal(err)
	}
	t.Logf("adapter %q backend %d, %d frames presented", c.Adapter().Name, c.Adapter().Backend, presented)
}

func TestSurfaceWin32NilWindow(t *testing.T) {
	c := newTestContext(t)
	if _, err := c.NewSurface(platform.SurfaceTarget{Kind: platform.SurfaceWin32}); err == nil {
		t.Fatal("NewSurface accepted a nil HWND")
	}
}

// newTestTarget returns a shown w×h window surface target. Create it before
// the Context so that the Context is closed before the window.
func newTestTarget(t *testing.T, w, h int) platform.SurfaceTarget {
	t.Helper()
	_, target := newWin32Window(t, w, h)
	return target
}
