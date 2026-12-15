//go:build darwin && arm64 && !ios

package metalprobe

import (
	"math"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/scene"
)

// Sample only our own window, excluding the drop shadow. WindowServer's
// composited contents are independent of the renderer's offscreen readback.
// The center marker is saturated so display color management and the title
// bar's size do not affect detection. No screenshots are saved.
func (w *probeWindow) checkMarker(t *testing.T, name string, want scene.Color) {
	t.Helper()
	var id uint32
	onMain(func() { id = uint32(send(w.win, "windowNumber")) })
	if id == 0 || int32(id) < 0 {
		t.Fatal("missing probe window ID")
	}
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	defer purego.Dlclose(cg)
	type rect struct{ X, Y, W, H float64 }
	var grab func(rect, uint32, uint32, uint32) uintptr
	var release func(uintptr)
	purego.RegisterLibFunc(&grab, cg, "CGWindowListCreateImage")
	purego.RegisterLibFunc(&release, cg, "CGImageRelease")
	sample := func() [3]float64 {
		pool := send(objc.ID(objc.GetClass("NSAutoreleasePool")), "new")
		defer send(pool, "drain")
		img := grab(rect{X: math.Inf(1), Y: math.Inf(1)}, 8, id, 1)
		if img == 0 {
			return [3]float64{-1, -1, -1}
		}
		defer release(img)
		rep := require(t, send(send(objc.ID(objc.GetClass("NSBitmapImageRep")), "alloc"), "initWithCGImage:", img), "window bitmap")
		defer send(rep, "release")
		c := send(rep, "colorAtX:y:", send(rep, "pixelsWide")/2, send(rep, "pixelsHigh")/2)
		c = require(t, send(c, "colorUsingColorSpace:", send(objc.ID(objc.GetClass("NSColorSpace")), "sRGBColorSpace")), "sRGB conversion")
		component := func(s string) float64 { return objc.Send[float64](c, objc.RegisterName(s)) }
		return [3]float64{component("redComponent"), component("greenComponent"), component("blueComponent")}
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := sample()
		if math.Abs(got[0]-float64(want.R)) < 0.25 && math.Abs(got[1]-float64(want.G)) < 0.25 && math.Abs(got[2]-float64(want.B)) < 0.25 {
			t.Logf("%s window=%d marker=%v", name, id, got)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s window=%d marker=%v, want %v", name, id, got, want)
		}
		time.Sleep(30 * time.Millisecond)
	}
}
