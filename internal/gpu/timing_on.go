//go:build ambi_metrics

package gpu

import (
	"context"
	"runtime/trace"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

// RenderTiming records surface calls from a single RenderMeasured attempt.
type RenderTiming struct {
	Acquire         time.Duration   // Sum of all CurrentTexture calls.
	PresentReturned time.Time       // Zero when Present was not called.
	Trace           bool            // Record subregions of the caller's frame trace.
	TraceCtx        context.Context // Optional trace task spanning UI and render threads.
}

// RenderMeasured renders the same way as Render, recording timings even if
// the attempt does not present a frame.
func (s *Surface) RenderMeasured(sc *scene.Scene, raster scene.GlyphRasterizer, timing *RenderTiming) error {
	timing.Acquire = 0
	timing.PresentReturned = time.Time{}
	return s.render(sc, raster, timing)
}

func traceRenderPhase(timing *RenderTiming, phase string, run func()) {
	if timing != nil && timing.Trace {
		ctx := timing.TraceCtx
		if ctx == nil {
			ctx = context.Background()
		}
		trace.WithRegion(ctx, phase, run)
	} else {
		run()
	}
}

func (s *Surface) currentTexture(timing *RenderTiming) (texture webgpu.Texture, status webgpu.SurfaceStatus) {
	s.c.enterWatch(CallAcquire)
	defer s.c.leaveWatch()
	h := s.nativeHandle()
	if timing == nil {
		if s.acquireStallThreshold <= 0 {
			return s.c.surface.CurrentTexture(h)
		}
		start := time.Now()
		texture, status = s.c.surface.CurrentTexture(h)
		s.recordAcquireDuration(time.Since(start))
		return texture, status
	}
	traceRenderPhase(timing, "acquire", func() {
		start := time.Now()
		texture, status = s.c.surface.CurrentTexture(h)
		d := time.Since(start)
		timing.Acquire += d
		s.recordAcquireDuration(d)
	})
	return texture, status
}

func (s *Surface) presentSurface(timing *RenderTiming) (status webgpu.SurfaceStatus) {
	s.c.enterWatch(CallPresent)
	defer s.c.leaveWatch()
	h := s.nativeHandle()
	if timing == nil {
		return s.c.surface.Present(h)
	}
	traceRenderPhase(timing, "present", func() {
		status = s.c.surface.Present(h)
		timing.PresentReturned = time.Now()
	})
	return status
}
