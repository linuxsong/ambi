//go:build ambi_metrics

package gpu

import "github.com/linuxsong/ambi/internal/platform"

const presentationMetricsEnabled = true

type surfacePresentationMetrics struct {
	nextFrame       uint64
	activePresented bool
}

// markPresentationPresented marks the active render pass as successfully
// presented so takePresentationGuard's defer does not cancel its binding.
func (s *Surface) markPresentationPresented() {
	s.activePresented = true
}

// SetNextFrame installs a one-shot submission ID for the next render call's
// surface acquisition. Render binds it before CurrentTexture acquire and
// cancels any unpresented binding or hardware callback slot on exit/retry.
func (s *Surface) SetNextFrame(frame uint64) {
	s.nextFrame = frame
}

func cancelPresentationBinding(binder platform.PresentationBinder, submitID uint64) {
	if binder != nil && submitID != 0 {
		binder.CancelAcquire(submitID)
	}
}

type renderPresentationGuard struct {
	s         *Surface
	binder    platform.PresentationBinder
	nextFrame uint64
	prepared  bool
}

func (s *Surface) takePresentationGuard() renderPresentationGuard {
	nextFrame := s.nextFrame
	s.nextFrame = 0
	s.activePresented = false
	return renderPresentationGuard{
		s:         s,
		binder:    s.target.Binder,
		nextFrame: nextFrame,
	}
}

func (g *renderPresentationGuard) prepareAcquire() {
	if g.binder != nil && g.nextFrame != 0 {
		g.binder.PrepareAcquire(g.nextFrame)
		g.prepared = true
	}
}

func (g *renderPresentationGuard) cancelIfPrepared() {
	if g.prepared {
		cancelPresentationBinding(g.binder, g.nextFrame)
		g.prepared = false
	}
}

func (g *renderPresentationGuard) cancelUnpresented() {
	if g.prepared && (g.s == nil || !g.s.activePresented) {
		cancelPresentationBinding(g.binder, g.nextFrame)
	}
}
