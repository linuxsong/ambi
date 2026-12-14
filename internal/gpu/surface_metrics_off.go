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
