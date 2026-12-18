//go:build !ambi_metrics

package gpu

const presentationMetricsEnabled = false

type surfacePresentationMetrics struct{}

type renderPresentationGuard struct{}

func (*Surface) takePresentationGuard() renderPresentationGuard {
	return renderPresentationGuard{}
}

func (*renderPresentationGuard) prepareAcquire() {}

func (*renderPresentationGuard) cancelIfPrepared() {}

func (*renderPresentationGuard) cancelUnpresented() {}

func (*Surface) markPresentationPresented() {}

// Compile-time reference keeping the zero-sized build-tag stub field alive.
var _ = func(s *Surface) {
	_ = s.surfacePresentationMetrics
}
