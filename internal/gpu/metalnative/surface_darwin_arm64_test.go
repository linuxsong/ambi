//go:build darwin && arm64 && !ios

package metalnative

import (
	"encoding/binary"
	"errors"
	"runtime"
	"structs"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

type cgPoint struct {
	_    structs.HostLayout
	X, Y float64
}

type cgRect struct {
	_      structs.HostLayout
	Origin cgPoint
	Size   cgSize
}

type surfaceTestObjC struct {
	once sync.Once
	err  error

	clsDelegate         objc.Class
	clsNoWindowDelegate objc.Class
	clsNilWindowDel     objc.Class
	clsNoOccWindow      objc.Class
	clsNoOccDelegate    objc.Class
	selFrame            objc.SEL
	selSetFrame         objc.SEL
	selZPos             objc.SEL
	selSetZPos          objc.SEL
	selCorner           objc.SEL
	selSetCorn          objc.SEL
	selMasks            objc.SEL
	selSetMasks         objc.SEL
	selGrav             objc.SEL
	selSetGrav          objc.SEL
	selScale            objc.SEL
	selSetScale         objc.SEL
	selColorspace       objc.SEL
	selSetColorspace    objc.SEL
	selOpaque           objc.SEL
	selSetOpaq          objc.SEL
	selPresTx           objc.SEL
	selSetPres          objc.SEL
	selSetDel           objc.SEL
	selDel              objc.SEL
	selDev              objc.SEL
	selPixFmt           objc.SEL
	selDrwSize          objc.SEL
	selMaxDrw           objc.SEL
	selDispSync         objc.SEL
	selFBOnly           objc.SEL
	selLayer            objc.SEL
	selRetainCount      objc.SEL

	msgCGRect     func(obj, sel uintptr) cgRect
	msgVoidCGRect func(obj, sel uintptr, r cgRect)
	msgF64        func(obj, sel uintptr) float64
	msgVoidF64    func(obj, sel uintptr, v float64)

	occlusion   atomic.Uint64
	noOccWinObj objc.ID
}

var surfObjC surfaceTestObjC

func initSurfaceTestObjC(t *testing.T, rt *mtlRuntime) {
	t.Helper()
	surfObjC.once.Do(func() {
		var err error
		nsObject := objc.GetClass("NSObject")
		reg := func(name string, methods []objc.MethodDef) objc.Class {
			if err != nil {
				return 0
			}
			var cls objc.Class
			cls, err = objc.RegisterClass(name, nsObject, nil, nil, methods)
			return cls
		}

		surfObjC.clsDelegate = reg("AmbiMetalNativeTestDelegate", []objc.MethodDef{
			{Cmd: objc.RegisterName("window"), Fn: func(self objc.ID, _ objc.SEL) objc.ID {
				return self
			}},
			{Cmd: objc.RegisterName("occlusionState"), Fn: func(objc.ID, objc.SEL) uint64 {
				return surfObjC.occlusion.Load()
			}},
		})
		surfObjC.clsNoWindowDelegate = reg("AmbiMetalNativeNoWindowDelegate", nil)
		surfObjC.clsNilWindowDel = reg("AmbiMetalNativeNilWindowDelegate", []objc.MethodDef{
			{Cmd: objc.RegisterName("window"), Fn: func(objc.ID, objc.SEL) objc.ID {
				return 0
			}},
		})
		surfObjC.clsNoOccWindow = reg("AmbiMetalNativeNoOccWindow", nil)
		surfObjC.clsNoOccDelegate = reg("AmbiMetalNativeNoOccDelegate", []objc.MethodDef{
			{Cmd: objc.RegisterName("window"), Fn: func(objc.ID, objc.SEL) objc.ID {
				return surfObjC.noOccWinObj
			}},
		})
		if err != nil {
			surfObjC.err = err
			return
		}
		surfObjC.noOccWinObj = objc.ID(rt.allocInit(uintptr(surfObjC.clsNoOccWindow)))

		surfObjC.selFrame = objc.RegisterName("frame")
		surfObjC.selSetFrame = objc.RegisterName("setFrame:")
		surfObjC.selZPos = objc.RegisterName("zPosition")
		surfObjC.selSetZPos = objc.RegisterName("setZPosition:")
		surfObjC.selCorner = objc.RegisterName("cornerRadius")
		surfObjC.selSetCorn = objc.RegisterName("setCornerRadius:")
		surfObjC.selMasks = objc.RegisterName("masksToBounds")
		surfObjC.selSetMasks = objc.RegisterName("setMasksToBounds:")
		surfObjC.selGrav = objc.RegisterName("contentsGravity")
		surfObjC.selSetGrav = objc.RegisterName("setContentsGravity:")
		surfObjC.selScale = objc.RegisterName("contentsScale")
		surfObjC.selSetScale = objc.RegisterName("setContentsScale:")
		surfObjC.selColorspace = objc.RegisterName("colorspace")
		surfObjC.selSetColorspace = objc.RegisterName("setColorspace:")
		surfObjC.selOpaque = objc.RegisterName("isOpaque")
		surfObjC.selSetOpaq = objc.RegisterName("setOpaque:")
		surfObjC.selPresTx = objc.RegisterName("presentsWithTransaction")
		surfObjC.selSetPres = objc.RegisterName("setPresentsWithTransaction:")
		surfObjC.selSetDel = objc.RegisterName("setDelegate:")
		surfObjC.selDel = objc.RegisterName("delegate")
		surfObjC.selDev = objc.RegisterName("device")
		surfObjC.selPixFmt = objc.RegisterName("pixelFormat")
		surfObjC.selDrwSize = objc.RegisterName("drawableSize")
		surfObjC.selMaxDrw = objc.RegisterName("maximumDrawableCount")
		surfObjC.selDispSync = objc.RegisterName("displaySyncEnabled")
		surfObjC.selFBOnly = objc.RegisterName("framebufferOnly")
		surfObjC.selLayer = objc.RegisterName("layer")
		surfObjC.selRetainCount = objc.RegisterName("retainCount")

		purego.RegisterFunc(&surfObjC.msgCGRect, rt.msgSend)
		purego.RegisterFunc(&surfObjC.msgVoidCGRect, rt.msgSend)
		purego.RegisterFunc(&surfObjC.msgF64, rt.msgSend)
		purego.RegisterFunc(&surfObjC.msgVoidF64, rt.msgSend)
		surfObjC.occlusion.Store(nsWindowOcclusionStateVisible)
	})
	if surfObjC.err != nil {
		t.Fatalf("initSurfaceTestObjC failed: %v", surfObjC.err)
	}
}

func newBareMetalLayer(t *testing.T, rt *mtlRuntime) uintptr {
	t.Helper()
	initSurfaceTestObjC(t, rt)
	var layer uintptr
	rt.withAutoreleasePool(func() {
		layer = rt.msgID(rt.clsCAMetalLayer, uintptr(surfObjC.selLayer))
		if layer != 0 {
			rt.retain(layer)
		}
	})
	if layer == 0 {
		t.Fatal("failed to allocate bare CAMetalLayer")
	}
	t.Cleanup(func() { rt.release(layer) })
	return layer
}

func newObjCInstance(t *testing.T, rt *mtlRuntime, cls objc.Class) uintptr {
	t.Helper()
	initSurfaceTestObjC(t, rt)
	obj := rt.allocInit(uintptr(cls))
	if obj == 0 {
		t.Fatal("failed to allocate ObjC test instance")
	}
	t.Cleanup(func() { rt.release(obj) })
	return obj
}

func setSurfaceHooksForTest(t *testing.T, h *surfaceTestHooks) {
	t.Helper()
	testSurfaceHooks.Store(h)
	t.Cleanup(func() { testSurfaceHooks.Store(nil) })
}

func metalLayerTarget(layer uintptr) platform.SurfaceTarget {
	return platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: layer}
}

func openSurfaceDevice(t *testing.T, maxInFlight int) *Device {
	t.Helper()
	dev, _, err := OpenWithOptions(OpenOptions{
		MaxInFlight:             maxInFlight,
		SuppressDiagnosticPrint: true,
	})
	if err != nil {
		t.Fatalf("OpenWithOptions(MaxInFlight=%d) failed: %v", maxInFlight, err)
	}
	return dev
}

func renderOneSurfaceFrame(t *testing.T, dev *Device, surf webgpu.Surface, clearColor webgpu.Color, doPresent bool) webgpu.SurfaceStatus {
	t.Helper()
	tex, status := dev.CurrentTexture(surf)
	if status != webgpu.SurfaceStatusOptimal || tex == 0 {
		t.Fatalf("CurrentTexture = (%d, %v), want non-zero + Optimal", tex, status)
	}
	view := dev.CreateTextureView(tex)
	if view == 0 {
		t.Fatalf("CreateTextureView failed: %v", dev.Fault())
	}
	enc := dev.CreateCommandEncoder()
	rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           view,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     clearColor,
		},
	})
	dev.EndRenderPass(rp)
	cb := dev.Finish(enc)
	dev.ReleaseCommandEncoder(enc)
	dev.Submit(cb)
	dev.ReleaseCommandBuffer(cb)

	var presStatus webgpu.SurfaceStatus
	if doPresent {
		presStatus = dev.Present(surf)
	}
	dev.ReleaseTextureView(view)
	dev.ReleaseTexture(tex)
	return presStatus
}

func submitClearWithoutPresent(t *testing.T, dev *Device, surf webgpu.Surface, clearColor webgpu.Color) webgpu.TextureView {
	t.Helper()
	tex, st := dev.CurrentTexture(surf)
	if st != webgpu.SurfaceStatusOptimal || tex == 0 {
		t.Fatalf("CurrentTexture = (%d, %v), want non-zero + Optimal", tex, st)
	}
	view := dev.CreateTextureView(tex)
	if view == 0 {
		t.Fatalf("CreateTextureView failed: %v", dev.Fault())
	}
	enc := dev.CreateCommandEncoder()
	rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore, ClearValue: clearColor,
		},
	})
	dev.EndRenderPass(rp)
	cb := dev.Finish(enc)
	dev.ReleaseCommandEncoder(enc)
	dev.Submit(cb)
	dev.ReleaseCommandBuffer(cb)
	return view
}

func TestSurfaceValidationAndCapabilities(t *testing.T) {
	dev := openSurfaceDevice(t, 1)
	defer dev.Close()

	// Reject wrong SurfaceKind, nil handle, and non-CAMetalLayer ObjC object.
	for _, tc := range []struct {
		name   string
		target func() (platform.SurfaceTarget, func())
	}{
		{
			name: "WrongKind",
			target: func() (platform.SurfaceTarget, func()) {
				return platform.SurfaceTarget{Kind: platform.SurfaceXlib, MetalLayer: 1}, nil
			},
		},
		{
			name: "ZeroHandle",
			target: func() (platform.SurfaceTarget, func()) {
				return platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer}, nil
			},
		},
		{
			name: "NonMetalLayerObject",
			target: func() (platform.SurfaceTarget, func()) {
				obj := dev.rt.allocInit(dev.rt.objcGetClass("NSObject"))
				return metalLayerTarget(obj), func() { dev.rt.release(obj) }
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, cleanup := tc.target()
			if cleanup != nil {
				defer cleanup()
			}
			surf, err := dev.CreateSurface(target)
			if surf != 0 || err == nil {
				t.Fatalf("CreateSurface(%s) = (%d, %v), want error", tc.name, surf, err)
			}
			if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageSurface {
				t.Fatalf("CreateSurface(%s) stage = (%v, %v), want StageSurface", tc.name, stage, ok)
			}
		})
	}

	layer := newBareMetalLayer(t, dev.rt)
	surf, err := dev.CreateSurface(metalLayerTarget(layer))
	if err != nil || surf == 0 {
		t.Fatalf("CreateSurface(bare layer) = (%d, %v)", surf, err)
	}
	defer dev.ReleaseSurface(surf)

	caps := dev.SurfaceCapabilities(surf)
	if len(caps.Formats) != 3 || caps.Formats[0] != webgpu.TextureFormatBGRA8Unorm || caps.Formats[1] != webgpu.TextureFormatRGBA8Unorm || caps.Formats[2] != webgpu.TextureFormatRGBA16Float {
		t.Fatalf("SurfaceCapabilities.Formats = %v, want [BGRA8Unorm RGBA8Unorm RGBA16Float]", caps.Formats)
	}
	if len(caps.AlphaModes) != 2 || caps.AlphaModes[0] != webgpu.AlphaModeAuto || caps.AlphaModes[1] != webgpu.AlphaModeOpaque {
		t.Fatalf("SurfaceCapabilities.AlphaModes = %v, want [Auto Opaque]", caps.AlphaModes)
	}
	t.Run("ExtendedLinearSRGBUnavailableOmitsRGBA16Float", func(t *testing.T) {
		extendedName := dev.rt.cgColorSpaceExtendedLinearSRGB
		dev.rt.cgColorSpaceExtendedLinearSRGB = 0
		defer func() { dev.rt.cgColorSpaceExtendedLinearSRGB = extendedName }()
		fallback := dev.SurfaceCapabilities(surf)
		if len(fallback.Formats) != 2 || fallback.Formats[0] != webgpu.TextureFormatBGRA8Unorm || fallback.Formats[1] != webgpu.TextureFormatRGBA8Unorm {
			t.Fatalf("fallback Formats = %v, want [BGRA8Unorm RGBA8Unorm]", fallback.Formats)
		}
		if len(fallback.ColorSpaces) != 2 || fallback.ColorSpaces[0] != webgpu.SurfaceColorSpaceSRGB || fallback.ColorSpaces[1] != webgpu.SurfaceColorSpaceDisplayP3 {
			t.Fatalf("fallback ColorSpaces = %v, want [srgb display-p3]", fallback.ColorSpaces)
		}
	})

	// Detached surface texture handles must reject further CreateTextureView calls.
	t.Run("DetachedTextureRejectsUse", func(t *testing.T) {
		d := openSurfaceDevice(t, 1)
		defer d.Close()
		s, serr := d.CreateSurface(metalLayerTarget(layer))
		if serr != nil {
			t.Fatalf("CreateSurface failed: %v", serr)
		}
		defer d.ReleaseSurface(s)
		d.ConfigureSurface(s, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 32, Height: 32, AlphaMode: webgpu.AlphaModeOpaque,
		})
		tex, st := d.CurrentTexture(s)
		if st != webgpu.SurfaceStatusOptimal || tex == 0 {
			t.Fatalf("CurrentTexture = (%d, %v)", tex, st)
		}
		if pst := d.Present(s); pst != webgpu.SurfaceStatusOptimal {
			t.Fatalf("Present = %v, want Optimal", pst)
		}
		if tv := d.CreateTextureView(tex); tv != 0 || d.Fault() == nil {
			t.Fatalf("CreateTextureView on detached texture = (%d, fault=%v), want (0, error)", tv, d.Fault())
		}
		d.ReleaseTexture(tex)
	})

	// Reject unsupported surface usages (zero, missing RenderAttachment, CopyDestination, unknown bits).
	for _, tc := range []struct {
		name  string
		usage webgpu.TextureUsage
	}{
		{name: "ZeroUsage", usage: 0},
		{name: "MissingRenderAttachment", usage: webgpu.TextureUsageCopySource},
		{name: "CopyDestinationRejected", usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopyDestination},
		{name: "UnknownUsageBit", usage: webgpu.TextureUsageRenderAttachment | (1 << 20)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := openSurfaceDevice(t, 1)
			defer d.Close()
			s, serr := d.CreateSurface(metalLayerTarget(layer))
			if serr != nil {
				t.Fatalf("CreateSurface failed: %v", serr)
			}
			defer d.ReleaseSurface(s)
			d.ConfigureSurface(s, webgpu.SurfaceConfiguration{
				Format: webgpu.TextureFormatBGRA8Unorm, Usage: tc.usage, Width: 32, Height: 32, AlphaMode: webgpu.AlphaModeOpaque,
			})
			if d.Fault() == nil {
				t.Fatalf("ConfigureSurface(%s) did not record validation fault", tc.name)
			}
		})
	}

	// Verify post-close calls fail cleanly without panicking.
	dev.Close()
	if got, cerr := dev.CreateSurface(metalLayerTarget(layer)); got != 0 || cerr == nil {
		t.Fatalf("CreateSurface after Close = (%d, %v), want error", got, cerr)
	}
	if tex, st := dev.CurrentTexture(surf); tex != 0 || st != webgpu.SurfaceStatusError {
		t.Fatalf("CurrentTexture after Close = (%d, %v), want (0, Error)", tex, st)
	}
	if st := dev.Present(surf); st != webgpu.SurfaceStatusError {
		t.Fatalf("Present after Close = %v, want Error", st)
	}
}

func TestSurfaceContinuousRenderK1AndK3(t *testing.T) {
	for _, k := range []int{1, 3} {
		t.Run("K="+string(rune('0'+k)), func(t *testing.T) {
			dev := openSurfaceDevice(t, k)
			defer dev.Close()
			if dev.MaxInFlight() != k {
				t.Fatalf("MaxInFlight = %d, want %d", dev.MaxInFlight(), k)
			}

			layer := newBareMetalLayer(t, dev.rt)
			surf, err := dev.CreateSurface(metalLayerTarget(layer))
			if err != nil {
				t.Fatalf("CreateSurface failed: %v", err)
			}
			dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
				Format:    webgpu.TextureFormatBGRA8Unorm,
				Usage:     webgpu.TextureUsageRenderAttachment,
				Width:     64,
				Height:    48,
				AlphaMode: webgpu.AlphaModeOpaque,
			})

			const frames = 12
			for i := range frames {
				st := renderOneSurfaceFrame(t, dev, surf, webgpu.Color{
					Red:   float64(i%4) * 0.25,
					Green: 0.3,
					Blue:  0.6,
					Alpha: 1,
				}, true)
				if st != webgpu.SurfaceStatusOptimal {
					t.Fatalf("frame %d Present = %v, want Optimal", i, st)
				}
			}

			// Present command buffers must never consume draw ring slots.
			if got := dev.LastSubmittedSeq(); got != frames {
				t.Fatalf("LastSubmittedSeq = %d, want %d (presentCB must not consume inFlightRing)", got, frames)
			}
			dev.WaitIdle()
			dev.present.mu.Lock()
			pending := len(dev.present.pending)
			completing := dev.present.completing
			syncPending := dev.present.syncPending
			nextPres := dev.present.nextSeq
			dev.present.mu.Unlock()
			if pending != 0 || completing != 0 || syncPending != 0 || nextPres != frames+1 {
				t.Fatalf("presentTracker after WaitIdle: pending=%d completing=%d sync=%d nextSeq=%d", pending, completing, syncPending, nextPres)
			}
			if dev.Fault() != nil || dev.DeviceLost() {
				t.Fatalf("unexpected fault=%v lost=%v", dev.Fault(), dev.DeviceLost())
			}

			dev.ReleaseSurface(surf)
			snap := dev.snapshot()
			if snap.liveHandles != 0 || snap.leakedOnClose != 0 {
				t.Fatalf("unexpected handles after ReleaseSurface: %+v", snap)
			}
		})
	}
}

func TestSurfaceConfigurePreservesPlatformProperties(t *testing.T) {
	dev := openSurfaceDevice(t, 1)
	defer dev.Close()
	rt := dev.rt

	layer := newBareMetalLayer(t, rt)
	initSurfaceTestObjC(t, rt)
	del := newObjCInstance(t, rt, surfObjC.clsDelegate)
	grav := rt.newNSString("topLeft")
	defer rt.release(grav)

	wantFrame := cgRect{Origin: cgPoint{X: 13, Y: 17}, Size: cgSize{Width: 210, Height: 140}}
	const (
		wantZPos   = -7.0
		wantCorner = 11.5
		wantScale  = 2.0
	)
	surfObjC.msgVoidCGRect(layer, uintptr(surfObjC.selSetFrame), wantFrame)
	surfObjC.msgVoidF64(layer, uintptr(surfObjC.selSetZPos), wantZPos)
	surfObjC.msgVoidF64(layer, uintptr(surfObjC.selSetCorn), wantCorner)
	rt.msgVoidBool(layer, uintptr(surfObjC.selSetMasks), true)
	rt.msgVoidPtr(layer, uintptr(surfObjC.selSetGrav), grav)
	rt.msgVoidBool(layer, uintptr(surfObjC.selSetPres), true)
	rt.msgVoidPtr(layer, uintptr(surfObjC.selSetDel), del)
	surfObjC.msgVoidF64(layer, uintptr(surfObjC.selSetScale), wantScale)
	rt.msgVoidBool(layer, uintptr(surfObjC.selSetOpaq), false)

	cgLib, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatalf("dlopen CoreGraphics: %v", err)
	}
	cfLib, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatalf("dlopen CoreFoundation: %v", err)
	}
	sysLib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatalf("dlopen libSystem: %v", err)
	}
	var (
		cgCreateCS  func(name uintptr) uintptr
		cgReleaseCS func(cs uintptr)
		cgCSGetName func(cs uintptr) uintptr
		cfEqual     func(a, b uintptr) uint8
		memcpyFn    func(dst unsafe.Pointer, src uintptr, n uintptr) uintptr
	)
	purego.RegisterLibFunc(&cgCreateCS, cgLib, "CGColorSpaceCreateWithName")
	purego.RegisterLibFunc(&cgReleaseCS, cgLib, "CGColorSpaceRelease")
	purego.RegisterLibFunc(&cgCSGetName, cgLib, "CGColorSpaceGetName")
	purego.RegisterLibFunc(&cfEqual, cfLib, "CFEqual")
	purego.RegisterLibFunc(&memcpyFn, sysLib, "memcpy")
	symSRGB, err := purego.Dlsym(cgLib, "kCGColorSpaceSRGB")
	if err != nil {
		t.Fatalf("dlsym kCGColorSpaceSRGB: %v", err)
	}
	var srgbName uintptr
	memcpyFn(unsafe.Pointer(&srgbName), symSRGB, unsafe.Sizeof(srgbName))
	if srgbName == 0 {
		t.Fatal("kCGColorSpaceSRGB is nil")
	}
	cs := cgCreateCS(srgbName)
	if cs == 0 {
		t.Fatal("CGColorSpaceCreateWithName(kCGColorSpaceSRGB) returned nil")
	}
	rt.msgVoidPtr(layer, uintptr(surfObjC.selSetColorspace), cs)
	cgReleaseCS(cs)

	assertPlatformProps := func(label string, wantOpaque bool) {
		t.Helper()
		if got := surfObjC.msgCGRect(layer, uintptr(surfObjC.selFrame)); got != wantFrame {
			t.Fatalf("%s: frame mutated: got %+v, want %+v", label, got, wantFrame)
		}
		if got := surfObjC.msgF64(layer, uintptr(surfObjC.selZPos)); got != wantZPos {
			t.Fatalf("%s: zPosition mutated: got %v, want %v", label, got, wantZPos)
		}
		if got := surfObjC.msgF64(layer, uintptr(surfObjC.selCorner)); got != wantCorner {
			t.Fatalf("%s: cornerRadius mutated: got %v, want %v", label, got, wantCorner)
		}
		if !rt.msgBool(layer, uintptr(surfObjC.selMasks)) {
			t.Fatalf("%s: masksToBounds mutated to false", label)
		}
		if got := rt.nsStringToGo(rt.msgID(layer, uintptr(surfObjC.selGrav))); got != "topLeft" {
			t.Fatalf("%s: contentsGravity mutated: got %q, want topLeft", label, got)
		}
		if !rt.msgBool(layer, uintptr(surfObjC.selPresTx)) {
			t.Fatalf("%s: presentsWithTransaction mutated to false", label)
		}
		if got := rt.msgID(layer, uintptr(surfObjC.selDel)); got != del {
			t.Fatalf("%s: delegate mutated: got %#x, want %#x", label, got, del)
		}
		if got := surfObjC.msgF64(layer, uintptr(surfObjC.selScale)); got != wantScale {
			t.Fatalf("%s: contentsScale mutated: got %v, want %v", label, got, wantScale)
		}
		gotCS := rt.msgID(layer, uintptr(surfObjC.selColorspace))
		if gotCS == 0 {
			t.Fatalf("%s: colorspace cleared to nil", label)
		}
		// CGColorSpaceGetName follows the Get Rule: do not CFRelease its result.
		gotName := cgCSGetName(gotCS)
		if gotName == 0 || cfEqual(gotName, srgbName) == 0 {
			t.Fatalf("%s: colorspace name mutated: got %#x, want kCGColorSpaceSRGB (%#x)", label, gotName, srgbName)
		}
		if got := rt.msgBool(layer, uintptr(surfObjC.selOpaque)); got != wantOpaque {
			t.Fatalf("%s: opaque = %v, want %v", label, got, wantOpaque)
		}
	}

	surf, err := dev.CreateSurface(metalLayerTarget(layer))
	if err != nil {
		t.Fatalf("CreateSurface failed: %v", err)
	}
	defer dev.ReleaseSurface(surf)

	// 1. AlphaModeAuto + CopySource must leave opaque=false and framebufferOnly=false.
	dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
		Format:    webgpu.TextureFormatBGRA8Unorm,
		Usage:     webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Width:     128,
		Height:    96,
		AlphaMode: webgpu.AlphaModeAuto,
	})
	assertPlatformProps("AlphaModeAuto", false)
	if got := rt.msgID(layer, uintptr(surfObjC.selDev)); got != dev.device {
		t.Fatalf("layer.device = %#x, want %#x", got, dev.device)
	}
	if got := rt.msgU64(layer, uintptr(surfObjC.selPixFmt)); got != mtlPixelFormatBGRA8Unorm {
		t.Fatalf("layer.pixelFormat = %d, want %d", got, mtlPixelFormatBGRA8Unorm)
	}
	if got := rt.msgCGSize(layer, uintptr(surfObjC.selDrwSize)); got != (cgSize{Width: 128, Height: 96}) {
		t.Fatalf("layer.drawableSize = %+v, want {128 96}", got)
	}
	if got := rt.msgU64(layer, uintptr(surfObjC.selMaxDrw)); got != defaultMaximumDrawableCount {
		t.Fatalf("layer.maximumDrawableCount = %d, want %d", got, defaultMaximumDrawableCount)
	}
	if !rt.msgBool(layer, uintptr(surfObjC.selDispSync)) {
		t.Fatal("layer.displaySyncEnabled = false, want true")
	}
	if rt.msgBool(layer, uintptr(surfObjC.selFBOnly)) {
		t.Fatal("layer.framebufferOnly = true with CopySource usage, want false")
	}

	// 2. AlphaModeOpaque + RenderAttachment only, run off-main without outer CATransaction.
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format:    webgpu.TextureFormatRGBA8Unorm,
			Usage:     webgpu.TextureUsageRenderAttachment,
			Width:     80,
			Height:    60,
			AlphaMode: webgpu.AlphaModeOpaque,
		})
	}()
	<-done
	assertPlatformProps("AlphaModeOpaque", true)
	if got := rt.msgU64(layer, uintptr(surfObjC.selPixFmt)); got != mtlPixelFormatRGBA8Unorm {
		t.Fatalf("layer.pixelFormat = %d, want %d", got, mtlPixelFormatRGBA8Unorm)
	}
	if got := rt.msgCGSize(layer, uintptr(surfObjC.selDrwSize)); got != (cgSize{Width: 80, Height: 60}) {
		t.Fatalf("layer.drawableSize = %+v, want {80 60}", got)
	}
	if !rt.msgBool(layer, uintptr(surfObjC.selFBOnly)) {
		t.Fatal("layer.framebufferOnly = false with RenderAttachment only, want true")
	}
}

func TestSurfaceCATransactionFlushAndPanicSafety(t *testing.T) {
	dev := openSurfaceDevice(t, 1)
	defer dev.Close()
	rt := dev.rt
	layer := newBareMetalLayer(t, rt)
	surf, err := dev.CreateSurface(metalLayerTarget(layer))
	if err != nil {
		t.Fatalf("CreateSurface failed: %v", err)
	}
	defer dev.ReleaseSurface(surf)

	cfg := webgpu.SurfaceConfiguration{
		Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 64, Height: 64, AlphaMode: webgpu.AlphaModeOpaque,
	}

	runOffMain := func(fn func()) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if !rt.isMainThread() {
			fn()
			return
		}
		// Hold the main OS thread until fn finishes on a worker OS thread.
		done := make(chan struct{})
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			defer close(done)
			fn()
		}()
		<-done
	}

	var flushes atomic.Int64
	setSurfaceHooksForTest(t, &surfaceTestHooks{
		onLayerConfigFlush: func() { flushes.Add(1) },
	})

	// 1. Off-main with no explicit outer transaction (state 0 or implicit 1) must
	// flush once and leave currentState == 0.
	runOffMain(func() {
		if got := uint32(rt.msgU64(rt.clsCATransaction, rt.selCurrentState)); got&caTransactionStateExplicit != 0 {
			t.Errorf("initial off-main currentState = %#x, expected no explicit transaction", got)
		}
		dev.ConfigureSurface(surf, cfg)
		if got := uint32(rt.msgU64(rt.clsCATransaction, rt.selCurrentState)); got != 0 {
			t.Errorf("post-configure off-main currentState = %#x, want 0", got)
		}
	})
	if got := flushes.Load(); got != 1 {
		t.Fatalf("off-main flush count = %d, want 1", got)
	}

	// 2. Off-main with explicit outer CATransaction (state 2) must not flush early.
	flushes.Store(0)
	runOffMain(func() {
		rt.msgVoid(rt.clsCATransaction, rt.selFlush)
		rt.msgVoid(rt.clsCATransaction, rt.selBegin)
		if got := uint32(rt.msgU64(rt.clsCATransaction, rt.selCurrentState)); got&caTransactionStateExplicit == 0 {
			t.Errorf("outer begin currentState = %#x, want explicit bit", got)
		}
		dev.ConfigureSurface(surf, cfg)
		if got := flushes.Load(); got != 0 {
			t.Errorf("outer-tx flush count = %d, want 0", got)
		}
		rt.msgVoid(rt.clsCATransaction, rt.selCommit)
		if got := uint32(rt.msgU64(rt.clsCATransaction, rt.selCurrentState)); got != 0 {
			t.Errorf("post-outer-commit currentState = %#x, want 0", got)
		}
	})

	// 3. Panic inside applyLayerConfig must still commit the transaction and skip flush.
	flushes.Store(0)
	setSurfaceHooksForTest(t, &surfaceTestHooks{
		beforeLayerConfigSet: func() { panic("injected layer config panic") },
		onLayerConfigFlush:   func() { flushes.Add(1) },
	})
	var recovered any
	runOffMain(func() {
		rt.msgVoid(rt.clsCATransaction, rt.selFlush)
		defer func() { recovered = recover() }()
		dev.ConfigureSurface(surf, cfg)
	})
	if recovered == nil {
		t.Fatal("expected injected panic to propagate")
	}
	if got := flushes.Load(); got != 0 {
		t.Fatalf("panic path flush count = %d, want 0", got)
	}
	runOffMain(func() {
		if got := uint32(rt.msgU64(rt.clsCATransaction, rt.selCurrentState)); got != 0 {
			t.Errorf("post-panic currentState = %#x, want 0", got)
		}
	})
}

func TestSurfaceFivePathDrawableReturnStress(t *testing.T) {
	dev := openSurfaceDevice(t, 3)
	defer dev.Close()
	rt := dev.rt
	layer := newBareMetalLayer(t, rt)

	cfg := webgpu.SurfaceConfiguration{
		Format:    webgpu.TextureFormatBGRA8Unorm,
		Usage:     webgpu.TextureUsageRenderAttachment,
		Width:     64,
		Height:    64,
		AlphaMode: webgpu.AlphaModeOpaque,
	}

	const rounds = 20
	for r := range rounds {
		surf, err := dev.CreateSurface(metalLayerTarget(layer))
		if err != nil {
			t.Fatalf("round %d CreateSurface failed: %v", r, err)
		}
		dev.ConfigureSurface(surf, cfg)

		// Path 1: normal Present.
		if st := renderOneSurfaceFrame(t, dev, surf, webgpu.Color{Red: 0.2, Alpha: 1}, true); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("round %d path 1 Present = %v", r, st)
		}

		// Path 2: unsubmitted revoke (CurrentTexture -> ReleaseTexture).
		tex2, st2 := dev.CurrentTexture(surf)
		if st2 != webgpu.SurfaceStatusOptimal || tex2 == 0 {
			t.Fatalf("round %d path 2 CurrentTexture = (%d, %v)", r, tex2, st2)
		}
		dev.ReleaseTexture(tex2)

		// Path 3: submitted revoke (CurrentTexture -> Submit -> ReleaseTexture without Present).
		renderOneSurfaceFrame(t, dev, surf, webgpu.Color{Green: 0.5, Alpha: 1}, false)

		// Path 4a-4c: Configure / Unconfigure / ReleaseSurface with unpresented drawable.
		tex4a, st4a := dev.CurrentTexture(surf)
		if st4a != webgpu.SurfaceStatusOptimal || tex4a == 0 {
			t.Fatalf("round %d path 4a CurrentTexture = (%d, %v)", r, tex4a, st4a)
		}
		dev.ConfigureSurface(surf, cfg)
		dev.ReleaseTexture(tex4a)

		tex4b, st4b := dev.CurrentTexture(surf)
		if st4b != webgpu.SurfaceStatusOptimal || tex4b == 0 {
			t.Fatalf("round %d path 4b CurrentTexture = (%d, %v)", r, tex4b, st4b)
		}
		dev.UnconfigureSurface(surf)
		dev.ReleaseTexture(tex4b)

		dev.ConfigureSurface(surf, cfg)
		tex4c, st4c := dev.CurrentTexture(surf)
		if st4c != webgpu.SurfaceStatusOptimal || tex4c == 0 {
			t.Fatalf("round %d path 4c CurrentTexture = (%d, %v)", r, tex4c, st4c)
		}
		dev.ReleaseSurface(surf)
		dev.ReleaseTexture(tex4c)

		// Path 4d: in-flight submitted texture detached by Configure/Unconfigure/ReleaseSurface
		// while skipping ReleaseTexture completely; the 3-drawable pool must remain usable
		// even before devSkip closes.
		devSkip := openSurfaceDevice(t, 1)
		skipSurf, err := devSkip.CreateSurface(metalLayerTarget(layer))
		if err != nil {
			devSkip.Close()
			t.Fatalf("round %d path 4d CreateSurface failed: %v", r, err)
		}
		devSkip.ConfigureSurface(skipSurf, cfg)
		view4d1 := submitClearWithoutPresent(t, devSkip, skipSurf, webgpu.Color{Red: 0.4, Alpha: 1})
		devSkip.ConfigureSurface(skipSurf, cfg)
		devSkip.ReleaseTextureView(view4d1)

		view4d2 := submitClearWithoutPresent(t, devSkip, skipSurf, webgpu.Color{Green: 0.4, Alpha: 1})
		devSkip.UnconfigureSurface(skipSurf)
		devSkip.ReleaseTextureView(view4d2)

		devSkip.ConfigureSurface(skipSurf, cfg)
		view4d3 := submitClearWithoutPresent(t, devSkip, skipSurf, webgpu.Color{Blue: 0.4, Alpha: 1})
		devSkip.ReleaseSurface(skipSurf)
		devSkip.ReleaseTextureView(view4d3)
		devSkip.WaitIdle()
		// Close after verifying the pool is already unblocked on dev.
		probeSurf, err := dev.CreateSurface(metalLayerTarget(layer))
		if err != nil {
			devSkip.Close()
			t.Fatalf("round %d path 4d probe CreateSurface failed: %v", r, err)
		}
		dev.ConfigureSurface(probeSurf, cfg)
		for range 4 {
			if st := renderOneSurfaceFrame(t, dev, probeSurf, webgpu.Color{Green: 1, Alpha: 1}, true); st != webgpu.SurfaceStatusOptimal {
				dev.ReleaseSurface(probeSurf)
				devSkip.Close()
				t.Fatalf("round %d path 4d pool blocked: Present = %v", r, st)
			}
		}
		dev.ReleaseSurface(probeSurf)
		devSkip.Close()

		// Path 5: DeviceLost / skip ReleaseTextureView & ReleaseTexture, reclaimed on Close.
		lostDev := openSurfaceDevice(t, 1)
		lostSurf, err := lostDev.CreateSurface(metalLayerTarget(layer))
		if err != nil {
			lostDev.Close()
			t.Fatalf("round %d path 5 CreateSurface failed: %v", r, err)
		}
		lostDev.ConfigureSurface(lostSurf, cfg)
		_ = submitClearWithoutPresent(t, lostDev, lostSurf, webgpu.Color{Red: 0.9, Alpha: 1})
		lostDev.LoseDevice()
		lostDev.Close()
	}

	// Verify the 3-drawable pool remains healthy and main device has zero leaks.
	surf, err := dev.CreateSurface(metalLayerTarget(layer))
	if err != nil {
		t.Fatalf("final CreateSurface failed: %v", err)
	}
	dev.ConfigureSurface(surf, cfg)
	for i := range 6 {
		if st := renderOneSurfaceFrame(t, dev, surf, webgpu.Color{Blue: 1, Alpha: 1}, true); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("final frame %d Present = %v, want Optimal", i, st)
		}
	}
	dev.WaitIdle()
	dev.ReleaseSurface(surf)
	if dev.Fault() != nil || dev.DeviceLost() {
		t.Fatalf("unexpected fault=%v lost=%v", dev.Fault(), dev.DeviceLost())
	}
	snap := dev.snapshot()
	if snap.liveHandles != 0 || snap.leakedOnClose != 0 {
		t.Fatalf("unexpected residual handles after stress test: %+v", snap)
	}
}

func TestSurfaceOcclusionAndResizeOutdatedRecovery(t *testing.T) {
	dev := openSurfaceDevice(t, 3)
	defer dev.Close()
	rt := dev.rt

	layer := newBareMetalLayer(t, rt)
	initSurfaceTestObjC(t, rt)
	defer surfObjC.occlusion.Store(nsWindowOcclusionStateVisible)

	surf, err := dev.CreateSurface(metalLayerTarget(layer))
	if err != nil {
		t.Fatalf("CreateSurface failed: %v", err)
	}
	defer dev.ReleaseSurface(surf)

	dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
		Format:    webgpu.TextureFormatBGRA8Unorm,
		Usage:     webgpu.TextureUsageRenderAttachment,
		Width:     64,
		Height:    64,
		AlphaMode: webgpu.AlphaModeOpaque,
	})

	// Negative delegate branches must not falsely report occlusion.
	for _, tc := range []struct {
		name string
		cls  objc.Class
	}{
		{name: "NoWindowSelector", cls: surfObjC.clsNoWindowDelegate},
		{name: "NilWindow", cls: surfObjC.clsNilWindowDel},
		{name: "NoOcclusionSelector", cls: surfObjC.clsNoOccDelegate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dObj := newObjCInstance(t, rt, tc.cls)
			rt.msgVoidPtr(layer, uintptr(surfObjC.selSetDel), dObj)
			tex, st := dev.CurrentTexture(surf)
			if st != webgpu.SurfaceStatusOptimal || tex == 0 {
				t.Fatalf("%s: CurrentTexture = (%d, %v), want Optimal", tc.name, tex, st)
			}
			dev.ReleaseTexture(tex)
		})
	}

	del := newObjCInstance(t, rt, surfObjC.clsDelegate)
	rt.msgVoidPtr(layer, uintptr(surfObjC.selSetDel), del)

	// 1. Mock delegate reporting occluded window must return SurfaceStatusOccluded.
	surfObjC.occlusion.Store(0)
	start := time.Now()
	tex, st := dev.CurrentTexture(surf)
	if tex != 0 || st != webgpu.SurfaceStatusOccluded {
		t.Fatalf("occluded CurrentTexture = (%d, %v), want (0, SurfaceStatusOccluded)", tex, st)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("occluded CurrentTexture took %v, expected immediate return", elapsed)
	}
	surfObjC.occlusion.Store(nsWindowOcclusionStateVisible)

	// 2. External pixelFormat mismatch must discard drawable and return Outdated without faulting.
	rt.msgVoidU64(layer, rt.selSetPixelFormat, mtlPixelFormatRGBA8Unorm)
	tex, st = dev.CurrentTexture(surf)
	if tex != 0 || st != webgpu.SurfaceStatusOutdated {
		t.Fatalf("format-mismatched CurrentTexture = (%d, %v), want (0, SurfaceStatusOutdated)", tex, st)
	}
	if dev.Fault() != nil {
		t.Fatalf("format mismatch faulted device: %v", dev.Fault())
	}

	// 3. External drawableSize mismatch must discard drawable and return Outdated without faulting.
	rt.msgVoidU64(layer, rt.selSetPixelFormat, mtlPixelFormatBGRA8Unorm)
	rt.msgVoidCGSize(layer, rt.selSetDrawableSize, cgSize{Width: 96, Height: 72})
	tex, st = dev.CurrentTexture(surf)
	if tex != 0 || st != webgpu.SurfaceStatusOutdated {
		t.Fatalf("resized CurrentTexture = (%d, %v), want (0, SurfaceStatusOutdated)", tex, st)
	}
	if dev.Fault() != nil {
		t.Fatalf("resize mismatch faulted device: %v", dev.Fault())
	}

	// Reconfiguring to the new size restores Optimal rendering and presentation.
	dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
		Format:    webgpu.TextureFormatBGRA8Unorm,
		Usage:     webgpu.TextureUsageRenderAttachment,
		Width:     96,
		Height:    72,
		AlphaMode: webgpu.AlphaModeOpaque,
	})
	if pst := renderOneSurfaceFrame(t, dev, surf, webgpu.Color{Red: 0.1, Green: 0.7, Blue: 0.4, Alpha: 1}, true); pst != webgpu.SurfaceStatusOptimal {
		t.Fatalf("post-resize Present = %v, want Optimal", pst)
	}
	dev.WaitIdle()
	if dev.Fault() != nil {
		t.Fatalf("unexpected fault after resize recovery: %v", dev.Fault())
	}
}

func TestSurfaceCurrentTextureConcurrentConfigChanges(t *testing.T) {
	cfg := webgpu.SurfaceConfiguration{
		Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 64, Height: 64, AlphaMode: webgpu.AlphaModeOpaque,
	}

	cases := []struct {
		name   string
		mutate func(d *Device, s webgpu.Surface)
		wantSt webgpu.SurfaceStatus
	}{
		{
			name: "ReconfigureFormatReturnsOutdated",
			mutate: func(d *Device, s webgpu.Surface) {
				next := cfg
				next.Format = webgpu.TextureFormatRGBA8Unorm
				d.ConfigureSurface(s, next)
			},
			wantSt: webgpu.SurfaceStatusOutdated,
		},
		{
			name:   "UnconfigureReturnsError",
			mutate: func(d *Device, s webgpu.Surface) { d.UnconfigureSurface(s) },
			wantSt: webgpu.SurfaceStatusError,
		},
		{
			name:   "ReleaseReturnsError",
			mutate: func(d *Device, s webgpu.Surface) { d.ReleaseSurface(s) },
			wantSt: webgpu.SurfaceStatusError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dev := openSurfaceDevice(t, 1)
			defer dev.Close()
			layer := newBareMetalLayer(t, dev.rt)
			surf, err := dev.CreateSurface(metalLayerTarget(layer))
			if err != nil {
				t.Fatalf("CreateSurface failed: %v", err)
			}
			dev.ConfigureSurface(surf, cfg)
			setSurfaceHooksForTest(t, &surfaceTestHooks{
				afterAcquireDrawable: func() { tc.mutate(dev, surf) },
			})
			tex, st := dev.CurrentTexture(surf)
			if tex != 0 || st != tc.wantSt {
				t.Fatalf("CurrentTexture = (%d, %v), want (0, %v)", tex, st, tc.wantSt)
			}
			if tc.name != "ReleaseReturnsError" {
				dev.ReleaseSurface(surf)
			}
		})
	}
}

func TestSurfacePresentsWithTransaction(t *testing.T) {
	dev := openSurfaceDevice(t, 3)
	defer dev.Close()
	rt := dev.rt

	layer := newBareMetalLayer(t, rt)
	rt.msgVoidBool(layer, uintptr(surfObjC.selSetPres), true)

	surf, err := dev.CreateSurface(metalLayerTarget(layer))
	if err != nil {
		t.Fatalf("CreateSurface failed: %v", err)
	}
	defer dev.ReleaseSurface(surf)

	dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
		Format:    webgpu.TextureFormatBGRA8Unorm,
		Usage:     webgpu.TextureUsageRenderAttachment,
		Width:     64,
		Height:    64,
		AlphaMode: webgpu.AlphaModeOpaque,
	})

	for i := range 6 {
		if st := renderOneSurfaceFrame(t, dev, surf, webgpu.Color{Red: 0.3, Green: float64(i) * 0.15, Alpha: 1}, true); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("tx frame %d Present = %v, want Optimal", i, st)
		}
	}
	dev.WaitIdle()
	dev.present.mu.Lock()
	pending := len(dev.present.pending)
	syncPending := dev.present.syncPending
	dev.present.mu.Unlock()
	if pending != 0 || syncPending != 0 || dev.Fault() != nil || dev.DeviceLost() {
		t.Fatalf("unexpected post-tx state: pending=%d sync=%d fault=%v lost=%v", pending, syncPending, dev.Fault(), dev.DeviceLost())
	}
	if got := rt.msgBool(layer, uintptr(surfObjC.selPresTx)); !got {
		t.Fatal("presentsWithTransaction was cleared")
	}
}

func TestSurfacePresentCompletionBarrierAndSyncClose(t *testing.T) {
	// 1. WaitIdle must block until handlePresentCompletion finishes fault latching.
	t.Run("WaitIdleSeesPresentCompletionFault", func(t *testing.T) {
		dev := openSurfaceDevice(t, 3)
		defer dev.Close()

		entered := make(chan struct{})
		release := make(chan struct{})
		setSurfaceHooksForTest(t, &surfaceTestHooks{
			beforePresentFinish: func() {
				close(entered)
				<-release
			},
		})

		dev.present.mu.Lock()
		dev.present.pending = append(dev.present.pending, pendingPresent{seq: 42})
		dev.present.mu.Unlock()

		compDone := make(chan struct{})
		go func() {
			dev.handlePresentCompletion(dev.epoch, 42, mtlCommandBufferStatusError, 1, "simulated present error")
			close(compDone)
		}()
		<-entered

		idleDone := make(chan struct{})
		go func() {
			dev.WaitIdle()
			close(idleDone)
		}()
		select {
		case <-idleDone:
			t.Fatal("WaitIdle returned before handlePresentCompletion finished latching fault")
		case <-time.After(30 * time.Millisecond):
		}

		close(release)
		<-idleDone
		<-compDone
		if dev.Fault() == nil {
			t.Fatal("dev.Fault() is nil immediately after WaitIdle returned")
		}
	})

	// 2. Close must wait for in-flight presentsWithTransaction waiter (syncPending).
	t.Run("CloseWaitsForSyncPresent", func(t *testing.T) {
		dev := openSurfaceDevice(t, 3)
		rt := dev.rt
		layer := newBareMetalLayer(t, rt)
		rt.msgVoidBool(layer, uintptr(surfObjC.selSetPres), true)
		surf, err := dev.CreateSurface(metalLayerTarget(layer))
		if err != nil {
			dev.Close()
			t.Fatalf("CreateSurface failed: %v", err)
		}
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 32, Height: 32, AlphaMode: webgpu.AlphaModeOpaque,
		})
		tex, st := dev.CurrentTexture(surf)
		if st != webgpu.SurfaceStatusOptimal || tex == 0 {
			dev.Close()
			t.Fatalf("CurrentTexture = (%d, %v)", tex, st)
		}

		entered := make(chan struct{})
		release := make(chan struct{})
		setSurfaceHooksForTest(t, &surfaceTestHooks{
			beforeWaitScheduled: func() {
				close(entered)
				<-release
			},
		})

		presDone := make(chan webgpu.SurfaceStatus, 1)
		go func() { presDone <- dev.Present(surf) }()
		<-entered

		closeDone := make(chan struct{})
		go func() {
			dev.Close()
			close(closeDone)
		}()
		select {
		case <-closeDone:
			t.Fatal("Close returned while waitAndPresentDrawable was still active")
		case <-time.After(30 * time.Millisecond):
		}

		close(release)
		<-closeDone
		pst := <-presDone
		if pst != webgpu.SurfaceStatusError {
			t.Fatalf("Present during Close returned %v, want SurfaceStatusError", pst)
		}
		dev.present.mu.Lock()
		busy := dev.present.busyLocked()
		dev.present.mu.Unlock()
		if busy {
			t.Fatal("presentTracker still busy after Close and sync waiter completed")
		}
	})
}

func TestSurfaceConcurrentWaitIdleDeviceLostAndClose(t *testing.T) {
	// 1. DeviceLost must wake a WaitIdle waiting on an incomplete presentCB.
	t.Run("WaitIdleWakesOnDeviceLost", func(t *testing.T) {
		dev := openSurfaceDevice(t, 3)
		defer dev.Close()

		dev.present.mu.Lock()
		dev.present.pending = append(dev.present.pending, pendingPresent{seq: 9999})
		dev.present.mu.Unlock()

		done := make(chan struct{})
		go func() {
			dev.WaitIdle()
			close(done)
		}()
		time.Sleep(10 * time.Millisecond)
		dev.LoseDevice()

		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("WaitIdle deadlocked waiting for pending present after DeviceLost")
		}
	})

	// 2. Drain more than stackRel capacity (8) real retained ObjC objects on Close.
	t.Run("DrainPresentOverStackCapOnClose", func(t *testing.T) {
		dev := openSurfaceDevice(t, 3)
		initSurfaceTestObjC(t, dev.rt)
		nsObj := dev.rt.objcGetClass("NSObject")
		tracked := make([]uintptr, 0, 15)
		defer func() {
			for _, obj := range tracked {
				dev.rt.release(obj)
			}
		}()

		dev.present.mu.Lock()
		for i := range 10 {
			cb := dev.rt.allocInit(nsObj)
			dev.rt.retain(cb) // hold test ref so retainCount drops 2 -> 1 on drainPresent
			tracked = append(tracked, cb)
			var drw uintptr
			if i < 5 {
				drw = dev.rt.allocInit(nsObj)
				dev.rt.retain(drw)
				tracked = append(tracked, drw)
			}
			dev.present.pending = append(dev.present.pending, pendingPresent{
				seq:      uint64(100 + i),
				cb:       cb,
				drawable: drw,
			})
		}
		dev.present.mu.Unlock()

		done := make(chan struct{})
		go func() {
			dev.Close()
			close(done)
		}()
		time.Sleep(10 * time.Millisecond)
		dev.LoseDevice()

		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("Close deadlocked draining >8 pending presents")
		}
		dev.present.mu.Lock()
		rem := len(dev.present.pending)
		closed := dev.present.closed
		dev.present.mu.Unlock()
		if rem != 0 || !closed {
			t.Fatalf("after Close: pending=%d closed=%v, want 0 and true", rem, closed)
		}
		for i, obj := range tracked {
			if rc := dev.rt.msgU64(obj, uintptr(surfObjC.selRetainCount)); rc != 1 {
				t.Fatalf("tracked[%d] retainCount = %d, want 1 (drainPresent must release every overflow item exactly once)", i, rc)
			}
		}
	})

	// 3. Concurrent WaitIdle/Close with real bare-layer rendering must stay race-free.
	t.Run("ConcurrentRenderWaitIdleAndClose", func(t *testing.T) {
		for range 5 {
			dev := openSurfaceDevice(t, 3)
			layer := newBareMetalLayer(t, dev.rt)
			surf, err := dev.CreateSurface(metalLayerTarget(layer))
			if err != nil {
				dev.Close()
				t.Fatalf("CreateSurface failed: %v", err)
			}
			dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
				Format:    webgpu.TextureFormatBGRA8Unorm,
				Usage:     webgpu.TextureUsageRenderAttachment,
				Width:     48,
				Height:    48,
				AlphaMode: webgpu.AlphaModeOpaque,
			})

			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				for range 4 {
					tex, st := dev.CurrentTexture(surf)
					if st != webgpu.SurfaceStatusOptimal || tex == 0 {
						return
					}
					_ = dev.Present(surf)
					dev.ReleaseTexture(tex)
				}
			}()
			go func() {
				defer wg.Done()
				for range 4 {
					dev.WaitIdle()
				}
			}()
			time.Sleep(2 * time.Millisecond)
			dev.Close()

			done := make(chan struct{})
			go func() {
				wg.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("concurrent render/WaitIdle/Close deadlocked")
			}
		}
	})
}

func TestSurfaceTestCGRectLayout(t *testing.T) {
	if unsafe.Sizeof(cgRect{}) != 32 || unsafe.Offsetof(cgRect{}.Size) != 16 {
		t.Fatalf("unexpected cgRect layout: size=%d sizeOff=%d", unsafe.Sizeof(cgRect{}), unsafe.Offsetof(cgRect{}.Size))
	}
}

func TestSurfaceEDRMappingFallbacks(t *testing.T) {
	dev := &Device{rt: &mtlRuntime{
		cgColorSpaceSRGB:               1,
		cgColorSpaceDisplayP3:          2,
		cgColorSpaceExtendedLinearSRGB: 3,
		cgColorSpaceCreateWithName:     func(name uintptr) uintptr { return name },
		cgColorSpaceRelease:            func(uintptr) {},
	}}
	for _, tc := range []struct {
		colorSpace webgpu.SurfaceColorSpace
		wantName   uintptr
	}{
		{webgpu.SurfaceColorSpaceSRGB, 1},
		{webgpu.SurfaceColorSpaceDisplayP3, 2},
		{webgpu.SurfaceColorSpaceExtendedLinearSRGB, 3},
	} {
		name, ok := dev.colorSpaceName(tc.colorSpace)
		if !ok || name != tc.wantName {
			t.Errorf("colorSpaceName(%v) = (%d, %v), want (%d, true)", tc.colorSpace, name, ok, tc.wantName)
		}
	}
	if name, ok := dev.colorSpaceName(webgpu.SurfaceColorSpace(99)); ok || name != 0 {
		t.Fatalf("unknown colorSpaceName = (%d, %v), want (0, false)", name, ok)
	}
	if !dev.colorSpaceAvailable(3) || dev.colorSpaceAvailable(0) {
		t.Fatal("colorSpaceAvailable did not preserve nil-name fallback")
	}
	dev.rt.cgColorSpaceRelease = nil
	if dev.colorSpaceAvailable(3) {
		t.Fatal("colorSpaceAvailable succeeded without CGColorSpaceRelease")
	}

	for _, tc := range []struct {
		format    webgpu.TextureFormat
		wantMtl   uint64
		wantBPP   uint64
		wantValid bool
	}{
		{webgpu.TextureFormatBGRA8Unorm, mtlPixelFormatBGRA8Unorm, 4, true},
		{webgpu.TextureFormatRGBA8Unorm, mtlPixelFormatRGBA8Unorm, 4, true},
		{webgpu.TextureFormatRGBA16Float, mtlPixelFormatRGBA16Float, 8, true},
		{webgpu.TextureFormatRGBA32Float, mtlPixelFormatInvalid, 0, false},
	} {
		mtlFmt, bpp, ok := toMetalSurfaceFormat(tc.format)
		if mtlFmt != tc.wantMtl || bpp != tc.wantBPP || ok != tc.wantValid {
			t.Errorf("toMetalSurfaceFormat(%v) = (%d, %d, %v), want (%d, %d, %v)", tc.format, mtlFmt, bpp, ok, tc.wantMtl, tc.wantBPP, tc.wantValid)
		}
	}
	if webgpu.IsValidSurfaceColorPair(webgpu.TextureFormatRGBA32Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB) {
		t.Fatal("RGBA32Float was accepted as a surface format")
	}
}

func TestSurfaceColorSpaceSwitchingAndRejection(t *testing.T) {
	dev := openSurfaceDevice(t, 1)
	defer dev.Close()
	rt := dev.rt

	layer := newBareMetalLayer(t, rt)
	initSurfaceTestObjC(t, rt)

	cgLib, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatalf("dlopen CoreGraphics: %v", err)
	}
	cfLib, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatalf("dlopen CoreFoundation: %v", err)
	}
	var (
		cgCSGetName func(cs uintptr) uintptr
		cfEqual     func(a, b uintptr) uint8
	)
	purego.RegisterLibFunc(&cgCSGetName, cgLib, "CGColorSpaceGetName")
	purego.RegisterLibFunc(&cfEqual, cfLib, "CFEqual")

	assertLayerColorSpace := func(label string, wantName uintptr) {
		t.Helper()
		gotCS := rt.msgID(layer, uintptr(surfObjC.selColorspace))
		if gotCS == 0 {
			t.Fatalf("%s: CAMetalLayer.colorspace is nil", label)
		}
		gotName := cgCSGetName(gotCS)
		if gotName == 0 || cfEqual(gotName, wantName) == 0 {
			t.Fatalf("%s: CAMetalLayer.colorspace name=%#x, want %#x", label, gotName, wantName)
		}
	}

	surf, err := dev.CreateSurface(metalLayerTarget(layer))
	if err != nil {
		t.Fatalf("CreateSurface failed: %v", err)
	}
	defer dev.ReleaseSurface(surf)

	caps := dev.SurfaceCapabilities(surf)
	if len(caps.ColorSpaces) != 3 || caps.ColorSpaces[0] != webgpu.SurfaceColorSpaceSRGB || caps.ColorSpaces[1] != webgpu.SurfaceColorSpaceDisplayP3 || caps.ColorSpaces[2] != webgpu.SurfaceColorSpaceExtendedLinearSRGB {
		t.Fatalf("SurfaceCapabilities.ColorSpaces = %v, want [srgb display-p3 extended-linear-srgb]", caps.ColorSpaces)
	}

	baseCfg := webgpu.SurfaceConfiguration{
		Format:     webgpu.TextureFormatBGRA8Unorm,
		Usage:      webgpu.TextureUsageRenderAttachment,
		Width:      64,
		Height:     48,
		AlphaMode:  webgpu.AlphaModeOpaque,
		ColorSpace: webgpu.SurfaceColorSpaceSRGB,
	}
	if err := dev.ConfigureSurfaceColor(surf, baseCfg); err != nil {
		t.Fatalf("initial SRGB ConfigureSurfaceColor failed: %v", err)
	}
	assertLayerColorSpace("initial SRGB", rt.cgColorSpaceSRGB)
	if got := rt.msgU64(layer, uintptr(surfObjC.selPixFmt)); got != mtlPixelFormatBGRA8Unorm {
		t.Fatalf("initial pixelFormat = %d, want BGRA8Unorm", got)
	}
	if rt.msgBool(layer, rt.selWantsExtendedDynamicRangeContent) {
		t.Fatal("initial SRGB wantsExtendedDynamicRangeContent = true")
	}

	// Switch SRGB -> DisplayP3 and confirm real CAMetalLayer.colorspace update.
	p3Cfg := baseCfg
	p3Cfg.ColorSpace = webgpu.SurfaceColorSpaceDisplayP3
	if err := dev.ConfigureSurfaceColor(surf, p3Cfg); err != nil {
		t.Fatalf("DisplayP3 ConfigureSurfaceColor failed: %v", err)
	}
	assertLayerColorSpace("switched DisplayP3", rt.cgColorSpaceDisplayP3)
	if got := rt.msgU64(layer, uintptr(surfObjC.selPixFmt)); got != mtlPixelFormatBGRA8Unorm {
		t.Fatalf("DisplayP3 pixelFormat = %d, want BGRA8Unorm", got)
	}
	if rt.msgBool(layer, rt.selWantsExtendedDynamicRangeContent) {
		t.Fatal("DisplayP3 wantsExtendedDynamicRangeContent = true")
	}

	// Render a frame under DisplayP3 configuration.
	if st := renderOneSurfaceFrame(t, dev, surf, webgpu.Color{Red: 1, Alpha: 1}, true); st != webgpu.SurfaceStatusOptimal {
		t.Fatalf("Present under DisplayP3 = %v, want Optimal", st)
	}

	// Switch DisplayP3 -> RGBA16Float ExtendedLinearSRGB and enable EDR.
	hdrCfg := baseCfg
	hdrCfg.Format = webgpu.TextureFormatRGBA16Float
	hdrCfg.ColorSpace = webgpu.SurfaceColorSpaceExtendedLinearSRGB
	if err := dev.ConfigureSurfaceColor(surf, hdrCfg); err != nil {
		t.Fatalf("ExtendedLinearSRGB ConfigureSurfaceColor failed: %v", err)
	}
	assertLayerColorSpace("switched ExtendedLinearSRGB", rt.cgColorSpaceExtendedLinearSRGB)
	if got := rt.msgU64(layer, uintptr(surfObjC.selPixFmt)); got != mtlPixelFormatRGBA16Float {
		t.Fatalf("ExtendedLinearSRGB pixelFormat = %d, want RGBA16Float", got)
	}
	if !rt.msgBool(layer, rt.selWantsExtendedDynamicRangeContent) {
		t.Fatal("ExtendedLinearSRGB wantsExtendedDynamicRangeContent = false")
	}

	// Switch back ExtendedLinearSRGB -> SRGB and explicitly disable EDR.
	if err := dev.ConfigureSurfaceColor(surf, baseCfg); err != nil {
		t.Fatalf("restore SRGB ConfigureSurfaceColor failed: %v", err)
	}
	assertLayerColorSpace("restored SRGB", rt.cgColorSpaceSRGB)
	if got := rt.msgU64(layer, uintptr(surfObjC.selPixFmt)); got != mtlPixelFormatBGRA8Unorm {
		t.Fatalf("restored SRGB pixelFormat = %d, want BGRA8Unorm", got)
	}
	if rt.msgBool(layer, rt.selWantsExtendedDynamicRangeContent) {
		t.Fatal("restored SRGB wantsExtendedDynamicRangeContent = true")
	}

	// Simulated CGColorSpaceCreateWithName returning nil must reject without
	// clearing existing kCGColorSpaceSRGB or poisoning the shared Device.
	dev.mu.Lock()
	surfaceState := dev.handles[uint64(surf)].(*surfaceRes)
	beforeFormat, beforeColorSpace, beforeGen := surfaceState.format, surfaceState.colorSpace, surfaceState.configGen
	dev.mu.Unlock()
	setSurfaceHooksForTest(t, &surfaceTestHooks{
		createColorSpace: func(uintptr) uintptr { return 0 },
	})
	if err := dev.ConfigureSurfaceColor(surf, p3Cfg); !errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
		t.Fatalf("nil CGColorSpace error = %v, want ErrSurfaceConfigRejected", err)
	}
	assertLayerColorSpace("after nil CGColorSpace rejection", rt.cgColorSpaceSRGB)
	if dev.Fault() != nil || dev.DeviceLost() {
		t.Fatalf("nil CGColorSpace poisoned shared device: fault=%v lost=%v", dev.Fault(), dev.DeviceLost())
	}
	dev.mu.Lock()
	afterFormat, afterColorSpace, afterGen := surfaceState.format, surfaceState.colorSpace, surfaceState.configGen
	dev.mu.Unlock()
	if afterFormat != beforeFormat || afterColorSpace != beforeColorSpace || afterGen != beforeGen {
		t.Fatalf("nil CGColorSpace mutated surface: before=%v/%v/%d after=%v/%v/%d", beforeFormat, beforeColorSpace, beforeGen, afterFormat, afterColorSpace, afterGen)
	}
	if rt.msgBool(layer, rt.selWantsExtendedDynamicRangeContent) {
		t.Fatal("nil CGColorSpace rejection changed wantsExtendedDynamicRangeContent")
	}
	testSurfaceHooks.Store(nil)

	// Every illegal pair must reject before validation and preserve both native
	// and Go surface state without poisoning the shared device.
	rgba16SRGB := hdrCfg
	rgba16SRGB.ColorSpace = webgpu.SurfaceColorSpaceSRGB
	rgba16P3 := hdrCfg
	rgba16P3.ColorSpace = webgpu.SurfaceColorSpaceDisplayP3
	bgra8HDR := baseCfg
	bgra8HDR.ColorSpace = webgpu.SurfaceColorSpaceExtendedLinearSRGB
	rgba8HDR := bgra8HDR
	rgba8HDR.Format = webgpu.TextureFormatRGBA8Unorm
	for _, invalidCfg := range []webgpu.SurfaceConfiguration{rgba16SRGB, rgba16P3, bgra8HDR, rgba8HDR} {
		dev.mu.Lock()
		s := dev.handles[uint64(surf)].(*surfaceRes)
		beforeFormat, beforeColorSpace, beforeGen := s.format, s.colorSpace, s.configGen
		dev.mu.Unlock()
		if err := dev.ConfigureSurfaceColor(surf, invalidCfg); !errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
			t.Fatalf("invalid pair %v/%v error = %v, want ErrSurfaceConfigRejected", invalidCfg.Format, invalidCfg.ColorSpace, err)
		}
		dev.mu.Lock()
		afterFormat, afterColorSpace, afterGen := s.format, s.colorSpace, s.configGen
		dev.mu.Unlock()
		if afterFormat != beforeFormat || afterColorSpace != beforeColorSpace || afterGen != beforeGen {
			t.Fatalf("invalid pair mutated surface: before=%v/%v/%d after=%v/%v/%d", beforeFormat, beforeColorSpace, beforeGen, afterFormat, afterColorSpace, afterGen)
		}
		assertLayerColorSpace("after invalid pair rejection", rt.cgColorSpaceSRGB)
		if dev.Fault() != nil || dev.DeviceLost() {
			t.Fatalf("invalid pair poisoned shared device: fault=%v lost=%v", dev.Fault(), dev.DeviceLost())
		}
	}

	// Direct ConfigureSurface with DisplayP3 still works cleanly after rejections.
	dev.ConfigureSurface(surf, p3Cfg)
	assertLayerColorSpace("direct ConfigureSurface DisplayP3", rt.cgColorSpaceDisplayP3)

	// Closed device reports surface/device error rather than ErrSurfaceConfigRejected.
	dev.Close()
	if err := dev.ConfigureSurfaceColor(surf, hdrCfg); err == nil || errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
		t.Fatalf("closed device ConfigureSurfaceColor = %v, want non-rejection error", err)
	}
}

func TestSurfaceRGBA16FloatSignedHDRReadback(t *testing.T) {
	dev := openSurfaceDevice(t, 1)
	defer dev.Close()
	rt := dev.rt
	layer := newBareMetalLayer(t, rt)
	surf, err := dev.CreateSurface(metalLayerTarget(layer))
	if err != nil {
		t.Fatalf("CreateSurface failed: %v", err)
	}
	defer dev.ReleaseSurface(surf)

	const width, height = uint32(4), uint32(1)
	cfg := webgpu.SurfaceConfiguration{
		Format:     webgpu.TextureFormatRGBA16Float,
		Usage:      webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Width:      width,
		Height:     height,
		AlphaMode:  webgpu.AlphaModeOpaque,
		ColorSpace: webgpu.SurfaceColorSpaceExtendedLinearSRGB,
	}
	if err := dev.ConfigureSurfaceColor(surf, cfg); err != nil {
		t.Fatalf("RGBA16Float ConfigureSurfaceColor failed: %v", err)
	}
	if got := rt.msgU64(layer, uintptr(surfObjC.selPixFmt)); got != mtlPixelFormatRGBA16Float {
		t.Fatalf("layer.pixelFormat = %d, want RGBA16Float", got)
	}
	if !rt.msgBool(layer, rt.selWantsExtendedDynamicRangeContent) {
		t.Fatal("RGBA16Float EDR surface did not enable wantsExtendedDynamicRangeContent")
	}

	tex, status := dev.CurrentTexture(surf)
	if status != webgpu.SurfaceStatusOptimal || tex == 0 {
		t.Fatalf("CurrentTexture = (%d, %v), want non-zero + Optimal", tex, status)
	}
	dev.mu.Lock()
	texRes := dev.handles[uint64(tex)].(*textureRes)
	gotBPP := texRes.bpp
	dev.mu.Unlock()
	if gotBPP != 8 {
		t.Fatalf("RGBA16Float surface texture bpp = %d, want 8", gotBPP)
	}
	view := dev.CreateTextureView(tex)
	if view == 0 {
		t.Fatalf("CreateTextureView failed: %v", dev.Fault())
	}
	buf := dev.CreateBuffer(webgpu.BufferDescriptor{
		Label: "rgba16float_surface_readback",
		Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
		Size:  256,
	})
	if buf == 0 {
		t.Fatalf("CreateBuffer failed: %v", dev.Fault())
	}
	defer dev.ReleaseBuffer(buf)

	clearColor := webgpu.Color{Red: -0.5, Green: 2, Blue: 1.25, Alpha: 1}
	enc := dev.CreateCommandEncoder()
	pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           view,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     clearColor,
		},
	})
	dev.EndRenderPass(pass)
	dev.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: height}},
		webgpu.Extent3D{Width: width, Height: height, DepthOrArrayLayers: 1},
	)
	cmd := dev.Finish(enc)
	dev.ReleaseCommandEncoder(enc)
	dev.Submit(cmd)
	dev.ReleaseCommandBuffer(cmd)
	if status := dev.Present(surf); status != webgpu.SurfaceStatusOptimal {
		t.Fatalf("Present = %v, want Optimal", status)
	}
	dev.ReleaseTextureView(view)
	dev.ReleaseTexture(tex)

	pixels := make([]byte, width*8)
	mapped := false
	dev.MapRead(buf, 0, 256, func(data []byte, mapErr error) {
		mapped = true
		if mapErr != nil {
			t.Fatalf("MapRead failed: %v", mapErr)
		}
		copy(pixels, data[:len(pixels)])
	})
	if !mapped {
		t.Fatal("MapRead callback not invoked")
	}
	want := [4]uint16{0xb800, 0x4000, 0x3d00, 0x3c00}
	for pixel := range int(width) {
		for channel := range 4 {
			offset := (pixel*4 + channel) * 2
			bits := binary.LittleEndian.Uint16(pixels[offset : offset+2])
			if bits != want[channel] {
				t.Fatalf("pixel %d channel %d bits = %#04x, want %#04x", pixel, channel, bits, want[channel])
			}
		}
	}
	if dev.Fault() != nil || dev.DeviceLost() {
		t.Fatalf("unexpected fault=%v lost=%v", dev.Fault(), dev.DeviceLost())
	}
}
