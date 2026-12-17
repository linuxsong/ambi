//go:build !ambi_metrics

package gpu

import "github.com/linuxsong/ambi/internal/gpu/webgpu"

type RenderTiming struct{}

func traceRenderPhase(_ *RenderTiming, _ string, run func()) { run() }

func (s *Surface) currentTexture(_ *RenderTiming) (webgpu.Texture, webgpu.SurfaceStatus) {
	s.c.enterWatch(CallAcquire)
	defer s.c.leaveWatch()
	return s.c.surface.CurrentTexture(s.nativeHandle())
}

func (s *Surface) presentSurface(_ *RenderTiming) webgpu.SurfaceStatus {
	s.c.enterWatch(CallPresent)
	defer s.c.leaveWatch()
	return s.c.surface.Present(s.nativeHandle())
}
