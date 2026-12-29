//go:build darwin && !ios && arm64

package darwin

import (
	"fmt"
	"image"
	"runtime"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
)

func TestWebViewSRGBColorSpaceAndSnapshot(t *testing.T) {
	api := loadCGColorSpaceTestAPI(t)
	if err := loadWebKit(); err != nil {
		t.Fatalf("loadWebKit: %v", err)
	}

	cg, err := purego.Dlopen(pathCG, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatalf("dlopen CoreGraphics: %v", err)
	}
	var (
		displayP3Name   uintptr
		createBitmapImg func(uintptr) uintptr
		releaseImage    func(uintptr)
	)
	if displayP3Name, err = loadPointer(cg, "kCGColorSpaceDisplayP3"); err != nil {
		t.Fatalf("loadPointer kCGColorSpaceDisplayP3: %v", err)
	}
	purego.RegisterLibFunc(&createBitmapImg, cg, "CGBitmapContextCreateImage")
	purego.RegisterLibFunc(&releaseImage, cg, "CGImageRelease")

	onAnyMain(t, func() {
		withPool(func() {
			if webColorSpaceSRGB == 0 || api.cfEqual(webColorSpaceSRGB, api.srgbName) == 0 {
				panic(fmt.Errorf("webColorSpaceSRGB = %#x, want kCGColorSpaceSRGB (%#x)", webColorSpaceSRGB, api.srgbName))
			}

			// Guard branches on createColorSpaceWithName.
			if got := createColorSpaceWithName(0, func(uintptr) uintptr { panic("must not call create") }); got != 0 {
				panic(fmt.Errorf("zero name returned %#x, want 0", got))
			}
			if got := createColorSpaceWithName(webColorSpaceSRGB, nil); got != 0 {
				panic(fmt.Errorf("nil create returned %#x, want 0", got))
			}

			// Direct createWebSRGBColorSpace returns managed kCGColorSpaceSRGB.
			cs := createWebSRGBColorSpace()
			if cs == 0 {
				panic("createWebSRGBColorSpace returned 0")
			}
			defer webColorSpaceRelease(cs)
			name := api.getName(cs)
			if name == 0 || api.cfEqual(name, api.srgbName) == 0 {
				panic(fmt.Errorf("created colorspace name = %#x, want kCGColorSpaceSRGB (%#x)", name, api.srgbName))
			}

			// Build a 1x1 Display P3 image directly in P3 byte encoding (204, 0, 0, 255).
			// CGContextSetRGBFillColor interprets inputs as DeviceRGB, so write raw P3 bytes.
			p3 := webColorSpaceCreateWithName(displayP3Name)
			if p3 == 0 {
				panic("failed to create kCGColorSpaceDisplayP3")
			}
			defer webColorSpaceRelease(p3)
			srcPix := []byte{204, 0, 0, 255}
			srcCtx := webBitmapCreate(unsafe.Pointer(&srcPix[0]), 1, 1, 8, 4, p3, 1)
			if srcCtx == 0 {
				panic("failed to create Display P3 bitmap context")
			}
			srcImg := createBitmapImg(srcCtx)
			webContextRelease(srcCtx)
			defer runtime.KeepAlive(srcPix)
			if srcImg == 0 {
				panic("failed to create Display P3 CGImage")
			}
			defer releaseImage(srcImg)

			nsImg := send(send(class("NSImage"), "alloc"), "initWithCGImage:size:", srcImg, nsSize{W: 1, H: 1})
			if nsImg == 0 {
				panic("failed to create NSImage")
			}
			defer send(nsImg, "release")

			// Verify paired create/release and managed sRGB conversion inside webSnapshotPixels.
			origCreate := webColorSpaceCreateWithName
			origRelease := webColorSpaceRelease
			defer func() {
				webColorSpaceCreateWithName = origCreate
				webColorSpaceRelease = origRelease
			}()

			var createCalls, releaseCalls int
			var lastName uintptr
			webColorSpaceCreateWithName = func(n uintptr) uintptr {
				createCalls++
				lastName = n
				return origCreate(n)
			}
			webColorSpaceRelease = func(s uintptr) {
				releaseCalls++
				origRelease(s)
			}
			var buf *image.RGBA
			got := webSnapshotPixels(nsImg, &buf)
			if got == nil || got.Bounds() != image.Rect(0, 0, 1, 1) {
				panic(fmt.Errorf("webSnapshotPixels returned %v, want 1x1 RGBA", got))
			}
			if createCalls != 1 || releaseCalls != 1 || api.cfEqual(lastName, api.srgbName) == 0 {
				panic(fmt.Errorf("ownership/colorspace mismatch: create=%d release=%d name=%#x", createCalls, releaseCalls, lastName))
			}
			// P3 (0.8, 0, 0) converts to sRGB (~223, 0, 0) under managed kCGColorSpaceSRGB,
			// whereas an unmanaged DeviceRGB copy preserves raw red (204).
			if got.Pix[0] < 220 || got.Pix[0] > 226 || got.Pix[1] != 0 || got.Pix[2] != 0 || got.Pix[3] != 255 {
				panic(fmt.Errorf("unexpected managed sRGB conversion for P3 (0.8,0,0): rgba=%v", got.Pix[:4]))
			}

			// Guard path: create returning 0 returns nil without calling release.
			createCalls, releaseCalls = 0, 0
			webColorSpaceCreateWithName = func(uintptr) uintptr {
				createCalls++
				return 0
			}
			webColorSpaceRelease = func(uintptr) {
				releaseCalls++
			}
			if fail := webSnapshotPixels(nsImg, &buf); fail != nil {
				panic(fmt.Errorf("space=0 returned %v, want nil", fail))
			}
			if createCalls != 1 || releaseCalls != 0 {
				panic(fmt.Errorf("space=0 ownership mismatch: create=%d release=%d, want 1/0", createCalls, releaseCalls))
			}
		})
	})
}
