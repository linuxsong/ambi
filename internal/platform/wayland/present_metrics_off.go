//go:build linux && !android && (amd64 || arm64) && !ambi_metrics

package wayland

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type windowPresentationMetrics struct{}

type framePresentationMetrics struct{}

func (*window) targetBinder() platform.PresentationBinder { return nil }

func (*waylandPresentFrame) prepareBeforePresentMetrics(*window) {}

func (*waylandPresentFrame) trackFeedbackProxyMetrics(uintptr) {}

func (*waylandPresentFrame) clearFeedbackProxyMetrics(uintptr) {}

func (*waylandPresentFrame) deliverPresentedMetrics(*window, time.Time, time.Duration, bool) {}

func (*waylandPresentFrame) deliverDiscardedMetrics(*window) {}

func (*window) abortPresentationMetrics(*waylandPresentFrame) {}
