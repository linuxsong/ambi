//go:build ambi_gpufault

package gpu

import (
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestFaultInjectionSurfacePresentAndLost(t *testing.T) {
	t.Cleanup(func() { webgpu.SetFaultForTest("") })

	t.Run("surface_creation", func(t *testing.T) {
		c, d := recordingContext(t)
		webgpu.SetFaultForTest("surface:1")
		if _, err := c.NewSurface(platform.SurfaceTarget{}); err == nil {
			t.Fatal("expected injected surface creation failure")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface {
			t.Fatalf("stage = (%v, %v), want surface", st, ok)
		}
		// Next creation succeeds once count=1 is consumed.
		s, err := c.NewSurface(platform.SurfaceTarget{})
		if err != nil {
			t.Fatalf("second NewSurface failed: %v", err)
		}
		s.Close()
		if len(d.Violations) != 0 {
			t.Fatalf("Strict violations: %v", d.Violations)
		}
	})

	t.Run("present", func(t *testing.T) {
		c, d := recordingContext(t)
		s := recordingSurface(t, c, 32, 32)
		webgpu.SetFaultForTest("present:1")
		if err := s.Render(surfaceFrame(), nil); err == nil {
			t.Fatal("expected injected present failure")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface {
			t.Fatalf("stage = (%v, %v), want surface", st, ok)
		}
		// Surface remains usable after bounded present fault.
		if err := s.Render(surfaceFrame(), nil); err != nil {
			t.Fatalf("second Render after bounded present fault failed: %v", err)
		}
		s.Close()
		c.Close()
		if len(d.Violations) != 0 {
			t.Fatalf("Strict violations: %v", d.Violations)
		}
	})

	t.Run("lost", func(t *testing.T) {
		c, d := recordingContext(t)
		s := recordingSurface(t, c, 32, 32)
		webgpu.SetFaultForTest("lost:1")
		if err := s.Render(surfaceFrame(), nil); err == nil {
			t.Fatal("expected injected lost failure")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("stage = (%v, %v), want device-lost", st, ok)
		}
		if !d.DeviceLost() {
			t.Fatal("expected DeviceLost() after injected lost fault")
		}
		s.Close()
		c.Close()
		if len(d.Violations) != 0 {
			t.Fatalf("Strict violations: %v", d.Violations)
		}
	})
}
