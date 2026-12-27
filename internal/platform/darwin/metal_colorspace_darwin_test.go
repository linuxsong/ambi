//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/metalnative"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
	"github.com/linuxsong/ambi/internal/platform"
)

type cgColorSpaceTestAPI struct {
	getName  func(cs uintptr) uintptr
	cfEqual  func(a, b uintptr) uint8
	srgbName uintptr
}

func loadCGColorSpaceTestAPI(t *testing.T) cgColorSpaceTestAPI {
	t.Helper()
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	cg, err := purego.Dlopen(pathCG, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatalf("dlopen CoreGraphics: %v", err)
	}
	cf, err := purego.Dlopen(pathCF, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatalf("dlopen CoreFoundation: %v", err)
	}
	var api cgColorSpaceTestAPI
	purego.RegisterLibFunc(&api.getName, cg, "CGColorSpaceGetName")
	purego.RegisterLibFunc(&api.cfEqual, cf, "CFEqual")
	srgb, err := loadPointer(cg, "kCGColorSpaceSRGB")
	if err != nil {
		t.Fatalf("loadPointer kCGColorSpaceSRGB: %v", err)
	}
	api.srgbName = srgb
	return api
}

func assertLayerColorSpaceSRGB(t *testing.T, label string, layer objc.ID, api cgColorSpaceTestAPI) {
	t.Helper()
	cs := uintptr(send(layer, "colorspace"))
	if cs == 0 {
		t.Fatalf("%s: CAMetalLayer.colorspace = 0, want kCGColorSpaceSRGB", label)
	}
	// CGColorSpaceGetName follows the Get Rule: never CFRelease its return value.
	name := api.getName(cs)
	if name == 0 || api.cfEqual(name, api.srgbName) == 0 {
		t.Fatalf("%s: CAMetalLayer.colorspace name = %#x, want kCGColorSpaceSRGB (%#x)", label, name, api.srgbName)
	}
}

func TestApplyMetalLayerColorSpaceOwnershipAndGuards(t *testing.T) {
	api := loadCGColorSpaceTestAPI(t)

	onAnyMain(t, func() {
		withPool(func() {
			bareLayer := send(class("CAMetalLayer"), "layer")
			if bareLayer == 0 {
				t.Fatal("CAMetalLayer layer returned 0")
			}
			send(bareLayer, "retain")
			defer send(bareLayer, "release")

			var createCount, releaseCount int
			fakeCreate := func(uintptr) uintptr {
				createCount++
				return 0x1234
			}
			fakeRelease := func(uintptr) {
				releaseCount++
			}

			// Guard 1: zero layer must not create or release.
			applyMetalLayerColorSpace(0, api.srgbName, fakeCreate, fakeRelease)
			if createCount != 0 || releaseCount != 0 {
				t.Fatalf("zero layer: create=%d release=%d, want 0/0", createCount, releaseCount)
			}

			// Guard 2: zero color space name must not create or release.
			applyMetalLayerColorSpace(uintptr(bareLayer), 0, fakeCreate, fakeRelease)
			if createCount != 0 || releaseCount != 0 {
				t.Fatalf("zero name: create=%d release=%d, want 0/0", createCount, releaseCount)
			}

			// Guard 3: nil create must not release.
			applyMetalLayerColorSpace(uintptr(bareLayer), api.srgbName, nil, fakeRelease)
			if releaseCount != 0 {
				t.Fatalf("nil create: release=%d, want 0", releaseCount)
			}

			// Guard 4: nil release must return before calling create to prevent leaks/panics.
			applyMetalLayerColorSpace(uintptr(bareLayer), api.srgbName, fakeCreate, nil)
			if createCount != 0 {
				t.Fatalf("nil release: create=%d, want 0", createCount)
			}

			// Guard 5: create returning 0 must neither release nor mutate layer.colorspace.
			zeroCreate := func(uintptr) uintptr {
				createCount++
				return 0
			}
			applyMetalLayerColorSpace(uintptr(bareLayer), api.srgbName, zeroCreate, fakeRelease)
			if createCount != 1 || releaseCount != 0 {
				t.Fatalf("create=0: create=%d release=%d, want 1/0", createCount, releaseCount)
			}
			if got := send(bareLayer, "colorspace"); got != 0 {
				t.Fatalf("create=0 mutated colorspace to %#x, want 0", got)
			}

			// Normal path: exactly one create paired with one release and retained on layer.
			createCount, releaseCount = 0, 0
			var createdCS, releasedCS uintptr
			applyMetalLayerColorSpace(
				uintptr(bareLayer),
				kCGColorSpaceSRGB,
				func(name uintptr) uintptr {
					createCount++
					createdCS = cgColorSpaceCreateWithName(name)
					return createdCS
				},
				func(cs uintptr) {
					releaseCount++
					releasedCS = cs
					cgColorSpaceRelease(cs)
				},
			)
			if createCount != 1 || releaseCount != 1 || createdCS == 0 || releasedCS != createdCS {
				t.Fatalf("normal path ownership mismatch: create=%d release=%d created=%#x released=%#x",
					createCount, releaseCount, createdCS, releasedCS)
			}
			assertLayerColorSpaceSRGB(t, "applyMetalLayerColorSpace", bareLayer, api)

			// Default helper path against the runtime-bound CoreGraphics symbols.
			defaultLayer := send(class("CAMetalLayer"), "layer")
			if defaultLayer == 0 {
				t.Fatal("default CAMetalLayer layer returned 0")
			}
			send(defaultLayer, "retain")
			defer send(defaultLayer, "release")
			applyDefaultMetalLayerColorSpace(defaultLayer)
			assertLayerColorSpaceSRGB(t, "applyDefaultMetalLayerColorSpace", defaultLayer, api)
		})
	})
}

func TestGUIMetalLayerDefaultSRGBColorSpace(t *testing.T) {
	requireGUI(t)
	api := loadCGColorSpaceTestAPI(t)

	t.Run("regular_window", func(t *testing.T) {
		w := openWindow(t, platform.WindowOptions{
			Title:  "ambi srgb regular window",
			Width:  200,
			Height: 140,
			Hidden: true,
		}, &recorder{})
		onMain(t, func() {
			assertLayerColorSpaceSRGB(t, "initial window", w.layer, api)
			w.syncLayer(320, 200, 2)
			assertLayerColorSpaceSRGB(t, "after syncLayer", w.layer, api)
		})
	})

	t.Run("tray_panel", func(t *testing.T) {
		_, panel := openTrayWithPanel(t, platform.TrayPanelOptions{
			Width:  240,
			Height: 180,
		}, &panelTrayHandler{}, &recorder{})
		onMain(t, func() {
			assertLayerColorSpaceSRGB(t, "initial tray panel", panel.layer, api)
			panel.syncLayer(280, 220, 2)
			assertLayerColorSpaceSRGB(t, "tray panel after syncLayer", panel.layer, api)
		})
	})
}

func TestGUIMetalLayerColorSpacePreservedAcrossGPUBackends(t *testing.T) {
	requireGUI(t)
	api := loadCGColorSpaceTestAPI(t)

	t.Run("metalnative", func(t *testing.T) {
		dev, _, err := metalnative.OpenWithOptions(metalnative.OpenOptions{
			SuppressDiagnosticPrint: true,
		})
		if err != nil {
			skipOrRequireGPU(t, fmt.Errorf("metalnative unavailable: %w", err))
		}
		w := openWindow(t, platform.WindowOptions{
			Title:  "ambi srgb metalnative",
			Width:  200,
			Height: 140,
			Hidden: true,
		}, &recorder{})

		var surf webgpu.Surface
		t.Cleanup(func() {
			onMain(t, func() {
				if surf != 0 {
					dev.ReleaseSurface(surf)
				}
				dev.Close()
			})
		})
		onMain(t, func() {
			assertLayerColorSpaceSRGB(t, "metalnative before configure", w.layer, api)
			target := w.Target()
			var serr error
			surf, serr = dev.CreateSurface(target)
			if serr != nil {
				panic(serr)
			}
			width, height, scale := w.Size()
			pw := uint32(max(1, int(math.Round(float64(width*scale)))))
			ph := uint32(max(1, int(math.Round(float64(height*scale)))))
			dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
				Format:    webgpu.TextureFormatBGRA8Unorm,
				Usage:     webgpu.TextureUsageRenderAttachment,
				Width:     pw,
				Height:    ph,
				AlphaMode: webgpu.AlphaModeOpaque,
			})
			if send(w.layer, "device") == 0 {
				panic("metalnative did not configure the window's CAMetalLayer")
			}
			if ferr := dev.Fault(); ferr != nil {
				panic(ferr)
			}
			assertLayerColorSpaceSRGB(t, "metalnative after configure", w.layer, api)
		})
	})

	t.Run("wgpunative", func(t *testing.T) {
		lib, err := wgpunative.Load()
		if errors.Is(err, wgpunative.ErrLibraryNotFound) {
			skipOrRequireGPU(t, fmt.Errorf("wgpu-native unavailable (run scripts/fetch-wgpu.sh): %w", err))
		}
		if err != nil {
			t.Fatal(err)
		}
		w := openWindow(t, platform.WindowOptions{
			Title:  "ambi srgb wgpunative",
			Width:  200,
			Height: 140,
			Hidden: true,
		}, &recorder{})

		var (
			ctx  *gpu.Context
			surf *gpu.Surface
		)
		t.Cleanup(func() {
			onMain(t, func() {
				if surf != nil {
					surf.Close()
				}
				if ctx != nil {
					if err := ctx.DeviceError(); err != nil {
						t.Errorf("wgpunative device error: %v", err)
					}
					ctx.Close()
				}
			})
		})
		onMain(t, func() {
			assertLayerColorSpaceSRGB(t, "wgpunative before configure", w.layer, api)
			target := w.Target()
			device, oerr := wgpunative.Open(lib, &target)
			if oerr != nil {
				panic(oerr)
			}
			var cerr error
			ctx, cerr = gpu.NewContext(device)
			if cerr != nil {
				panic(cerr)
			}
			surf, cerr = ctx.NewSurface(target)
			if cerr != nil {
				panic(cerr)
			}
			width, height, scale := w.Size()
			pw := max(1, int(math.Round(float64(width*scale))))
			ph := max(1, int(math.Round(float64(height*scale))))
			if cerr = surf.Configure(pw, ph); cerr != nil {
				panic(cerr)
			}
			if send(w.layer, "device") == 0 {
				panic("wgpunative did not configure the window's CAMetalLayer")
			}
			assertLayerColorSpaceSRGB(t, "wgpunative after configure", w.layer, api)
		})
	})
}
