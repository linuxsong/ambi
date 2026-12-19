//go:build darwin && !ios && arm64 && !ambi_metrics

package darwin

import (
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func initPresentProbe() {}

func finishPresentProbe() {}

func pinDiagnosticScreen(objc.ID) {}

func probeActive() bool { return false }

func probeAcquireStart() time.Time { return time.Time{} }

func probeAcquired(uint64, objc.ID, time.Time) {}

func probeFeedback(platform.PresentationFeedback) {}
