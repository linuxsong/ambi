//go:build ambimetalcompare && (darwin || linux) && !ios && !android

package metalprobe

import (
	"image"
	"runtime"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
	"github.com/linuxsong/ambi/internal/scene"
)

// The caller holds an OS thread until Close. A requested comparison must
// fail rather than silently skip if the pinned library or GPU is missing.
func baseline(t *testing.T) *gpu.Context {
	t.Helper()
	lib, err := wgpunative.Load()
	if err != nil {
		t.Fatal(err)
	}
	dev, err := wgpunative.Open(lib, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := gpu.NewContext(dev)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("wgpu adapter=%q backend=%v software=%v", ctx.Adapter().Name, ctx.Adapter().Backend, ctx.Adapter().Software)
	return ctx
}

func renderBaseline(t *testing.T, c *gpu.Context, s *scene.Scene) *image.RGBA {
	t.Helper()
	img, err := c.RenderImage(s, ink{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.DeviceError(); err != nil {
		t.Fatal(err)
	}
	return img
}

func TestWGPUReference(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	c := baseline(t)
	defer c.Close()
	for name, sc := range fixtures() {
		compare(t, name+"/wgpu-cpu", renderBaseline(t, c, sc), reference(sc))
	}
}

func TestWGPUProductionScenes(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	c := baseline(t)
	defer c.Close()
	simple := fixtures()
	for name, sc := range scenes() {
		if simple[name] == nil {
			checkCoverage(t, name, renderBaseline(t, c, sc))
		}
	}
}
