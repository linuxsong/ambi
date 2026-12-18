//go:build !ambi_metrics

package ui

import (
	"errors"
	"os"
	"time"
)

// appProfile is empty: profiling needs an ambi_metrics build.
type appProfile struct{}

type startupTimeline struct{}
type firstFrameStartupMetrics struct{}

func noteRunEnter() startupTimeline                 { return startupTimeline{} }
func (*startupTimeline) notePlatformStart()         {}
func (*startupTimeline) notePlatformEnd()           {}
func (*startupTimeline) noteFontEnd()               {}
func (*App) profileAttachStartup(startupTimeline)   {}
func (*App) profileReady()                          {}
func (*App) profileFirstWindowStart(*windowRuntime) {}
func (*App) profileFirstWindowEnd(*windowRuntime)   {}

// startProfile only explains why AMBI_PROFILE records nothing.
func (a *App) startProfile() {
	if os.Getenv(profileEnv) != "" {
		a.reportError(errors.New("ui: " + profileEnv + " needs a build with -tags ambi_metrics; ignored"))
	}
}

func (*App) stopProfile()                                                             {}
func (*App) profileWindow(*windowRuntime)                                             {}
func (*App) profileImageDecode(imageCompletion, bool)                                 {}
func (*windowRuntime) profileFirstSubmit(uint64, firstFrameStartupMetrics, time.Time) {}

// Compile-time reference keeping the zero-sized build-tag stub type and field alive.
var _ = func(a *App) {
	_ = a.appProfile
}
