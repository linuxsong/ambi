//go:build darwin && arm64 && !ios

package metalnative

import (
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

	clsDelegate objc.Class
	selFrame    objc.SEL
	selSetFrame objc.SEL
	selZPos     objc.SEL
	selSetZPos  objc.SEL
	selCorner   objc.SEL
	selSetCorn  objc.SEL
	selMasks    objc.SEL
	selSetMasks objc.SEL
	selGrav     objc.SEL
	selSetGrav  objc.SEL
	selScale    objc.SEL
	selSetScale objc.SEL
	selOpaque   objc.SEL
	selSetOpaq  objc.SEL
	selPresTx   objc.SEL
	selSetPres  objc.SEL
	selSetDel   objc.SEL
	selDel      objc.SEL
	selDev      objc.SEL
	selPixFmt   objc.SEL
	selDrwSize  objc.SEL
	selMaxDrw   objc.SEL
	selDispSync objc.SEL
	selFBOnly   objc.SEL
	selLayer    objc.SEL

	msgCGRect     func(obj, sel uintptr) cgRect
	msgVoidCGRect func(obj, sel uintptr, r cgRect)
	msgF64        func(obj, sel uintptr) float64
	msgVoidF64    func(obj, sel uintptr, v float64)

	occlusion atomic.Uint64
}

var surfObjC surfaceTestObjC

func initSurfaceTestObjC(t *testing.T, rt *mtlRuntime) {
	t.Helper()
	surfObjC.once.Do(func() {
		var err error
		surfObjC.clsDelegate, err = objc.RegisterClass(
			"AmbiMetalNativeTestDelegate",
			objc.GetClass("NSObject"),
			nil,
			nil,
			[]objc.MethodDef{
				{Cmd: objc.RegisterName("window"), Fn: func(self objc.ID, _ objc.SEL) objc.ID {
					return self
				}},
				{Cmd: objc.RegisterName("occlusionState"), Fn: func(objc.ID, objc.SEL) uint64 {
					return surfObjC.occlusion.Load()
				}},
			},
		)
		if err != nil {
			surfObjC.err = err
			return
		}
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

func newMockDelegate(t *testing.T, rt *mtlRuntime) uintptr {
	t.Helper()
	initSurfaceTestObjC(t, rt)
	del := rt.allocInit(uintptr(surfObjC.clsDelegate))
	if del == 0 {
		t.Fatal("failed to allocate mock delegate")
	}
	t.Cleanup(func() { rt.release(del) })
	return del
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

func TestSurfaceValidationAndCapabilities(t *testing.T) {
	dev := openSurfaceDevice(t, 1)
	defer dev.Close()

	// Reject wrong SurfaceKind, nil handle, and non-CAMetalLayer ObjC object.
	for _, tc := range []struct {
		name   string
		target platform.SurfaceTarget
	}{
		{name: "WrongKind", target: platform.SurfaceTarget{Kind: platform.SurfaceXlib, MetalLayer: 1}},
		{name: "ZeroHandle", target: platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: 0}},
		{name: "NonMetalLayerObject", target: metalLayerTarget(dev.rt.allocInit(dev.rt.objcGetClass("NSObject")))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "NonMetalLayerObject" {
				defer dev.rt.release(tc.target.MetalLayer)
			}
			surf, err := dev.CreateSurface(tc.target)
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
	if len(caps.Formats) != 2 || caps.Formats[0] != webgpu.TextureFormatBGRA8Unorm || caps.Formats[1] != webgpu.TextureFormatRGBA8Unorm {
		t.Fatalf("SurfaceCapabilities.Formats = %v, want [BGRA8Unorm RGBA8Unorm]", caps.Formats)
	}
	if len(caps.AlphaModes) != 2 || caps.AlphaModes[0] != webgpu.AlphaModeAuto || caps.AlphaModes[1] != webgpu.AlphaModeOpaque {
		t.Fatalf("SurfaceCapabilities.AlphaModes = %v, want [Auto Opaque]", caps.AlphaModes)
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
			nextPres := dev.present.nextSeq
			dev.present.mu.Unlock()
			if pending != 0 || nextPres != frames+1 {
				t.Fatalf("presentTracker after WaitIdle: pending=%d nextSeq=%d, want 0 and %d", pending, nextPres, frames+1)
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
	del := newMockDelegate(t, rt)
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

		// Path 4: Configure / Unconfigure / ReleaseSurface while holding unpresented drawable.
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

		// Path 5: DeviceLost / skip ReleaseTexture, reclaimed deterministically on Close.
		lostDev := openSurfaceDevice(t, 1)
		lostSurf, err := lostDev.CreateSurface(metalLayerTarget(layer))
		if err != nil {
			lostDev.Close()
			t.Fatalf("round %d path 5 CreateSurface failed: %v", r, err)
		}
		lostDev.ConfigureSurface(lostSurf, cfg)
		lostTex, lostSt := lostDev.CurrentTexture(lostSurf)
		if lostSt != webgpu.SurfaceStatusOptimal || lostTex == 0 {
			lostDev.Close()
			t.Fatalf("round %d path 5 CurrentTexture = (%d, %v)", r, lostTex, lostSt)
		}
		lostView := lostDev.CreateTextureView(lostTex)
		lostEnc := lostDev.CreateCommandEncoder()
		lostRP := lostDev.BeginRenderPass(lostEnc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{
				View: lostView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
				ClearValue: webgpu.Color{Red: 0.9, Alpha: 1},
			},
		})
		lostDev.EndRenderPass(lostRP)
		lostCB := lostDev.Finish(lostEnc)
		lostDev.ReleaseCommandEncoder(lostEnc)
		lostDev.Submit(lostCB)
		lostDev.ReleaseCommandBuffer(lostCB)
		lostDev.LoseDevice()
		// Intentionally omit ReleaseTextureView/ReleaseTexture to mirror abandon path.
		lostDev.Close()
	}

	// Verify the 3-drawable pool remains healthy without timeouts.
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
}

func TestSurfaceOcclusionAndResizeOutdatedRecovery(t *testing.T) {
	dev := openSurfaceDevice(t, 3)
	defer dev.Close()
	rt := dev.rt

	layer := newBareMetalLayer(t, rt)
	del := newMockDelegate(t, rt)
	rt.msgVoidPtr(layer, uintptr(surfObjC.selSetDel), del)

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

	// 2. External drawableSize mismatch must discard drawable and return Outdated without faulting.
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
	dev.present.mu.Unlock()
	if pending != 0 || dev.Fault() != nil || dev.DeviceLost() {
		t.Fatalf("unexpected post-tx state: pending=%d fault=%v lost=%v", pending, dev.Fault(), dev.DeviceLost())
	}
	if got := rt.msgBool(layer, uintptr(surfObjC.selPresTx)); !got {
		t.Fatal("presentsWithTransaction was cleared")
	}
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

	// 2. Drain more than stackRel capacity (8) pending entries cleanly on Close.
	t.Run("DrainPresentOverStackCapOnClose", func(t *testing.T) {
		dev := openSurfaceDevice(t, 3)
		dev.present.mu.Lock()
		for i := range 10 {
			dev.present.pending = append(dev.present.pending, pendingPresent{seq: uint64(100 + i)})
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
