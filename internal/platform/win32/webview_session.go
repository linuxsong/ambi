package win32

import "github.com/linuxsong/ambi/internal/platform"

// webHostPhase is the mutually exclusive lifecycle state of a Win32 WebView2 host.
type webHostPhase uint8

const (
	webPhaseStarting webHostPhase = iota
	webPhaseReady
	webPhaseTerminated
	webPhaseRecovering
	webPhaseBrowserLost
	webPhaseFailed
	webPhaseDisposed
)

type webTermStatus uint8

const (
	termStale webTermStatus = iota
	termDefer
	termReady
)

type webEventPolicy uint8

const (
	webEventLifecycle webEventPolicy = iota
	webEventNavigation
	webEventFallbackOnInactive
	webEventActiveOnly
)

type webEventAction uint8

const (
	webEventDrop webEventAction = iota
	webEventDeliver
	webEventFallback
)

// webEventMatrix encodes the 4x7 dispatch policy across event classes and host phases.
var webEventMatrix = [4][7]webEventAction{
	webEventLifecycle: {
		webPhaseStarting:    webEventDeliver,
		webPhaseReady:       webEventDeliver,
		webPhaseTerminated:  webEventDeliver,
		webPhaseRecovering:  webEventDeliver,
		webPhaseBrowserLost: webEventDeliver,
		webPhaseFailed:      webEventDrop,
		webPhaseDisposed:    webEventDrop,
	},
	webEventNavigation: {
		webPhaseStarting:    webEventDeliver,
		webPhaseReady:       webEventDeliver,
		webPhaseTerminated:  webEventFallback,
		webPhaseRecovering:  webEventDeliver,
		webPhaseBrowserLost: webEventFallback,
		webPhaseFailed:      webEventDrop,
		webPhaseDisposed:    webEventDrop,
	},
	webEventFallbackOnInactive: {
		webPhaseStarting:    webEventDeliver,
		webPhaseReady:       webEventDeliver,
		webPhaseTerminated:  webEventFallback,
		webPhaseRecovering:  webEventFallback,
		webPhaseBrowserLost: webEventFallback,
		webPhaseFailed:      webEventDrop,
		webPhaseDisposed:    webEventDrop,
	},
	webEventActiveOnly: {
		webPhaseStarting:    webEventDeliver,
		webPhaseReady:       webEventDeliver,
		webPhaseTerminated:  webEventDrop,
		webPhaseRecovering:  webEventDrop,
		webPhaseBrowserLost: webEventDrop,
		webPhaseFailed:      webEventDrop,
		webPhaseDisposed:    webEventDrop,
	},
}

func webEventActionFor(policy webEventPolicy, phase webHostPhase) webEventAction {
	return webEventMatrix[policy][phase]
}

// webSession is the single source of truth for a WebView2 host lifecycle phase,
// strictly monotonic epoch, pending termination notification batch, and deferred
// termination wake-up flag.
type webSession struct {
	phase        webHostPhase
	epoch        uint64
	pendingTerm  uint64
	termDeferred bool
}

func (s *webSession) isStarting() bool    { return s.phase == webPhaseStarting }
func (s *webSession) isReady() bool       { return s.phase == webPhaseReady }
func (s *webSession) isTerminated() bool  { return s.phase == webPhaseTerminated }
func (s *webSession) isRecovering() bool  { return s.phase == webPhaseRecovering }
func (s *webSession) isBrowserLost() bool { return s.phase == webPhaseBrowserLost }
func (s *webSession) isFailed() bool      { return s.phase == webPhaseFailed }
func (s *webSession) isDisposed() bool    { return s.phase == webPhaseDisposed }

func (s *webSession) hasMountedView() bool {
	return s.phase == webPhaseReady || s.phase == webPhaseTerminated || s.phase == webPhaseRecovering
}

func (s *webSession) matches(epoch uint64) bool { return s.epoch == epoch }

func (s *webSession) matchesStarting(epoch uint64) bool {
	return s.phase == webPhaseStarting && s.epoch == epoch
}

func (s *webSession) matchesReady(epoch uint64) bool {
	return s.phase == webPhaseReady && s.epoch == epoch
}

func (s *webSession) canOpenMenu(epoch uint64) bool {
	return s.phase == webPhaseReady && s.epoch == epoch
}

func (s *webSession) eventAction(policy webEventPolicy) webEventAction {
	return webEventActionFor(policy, s.phase)
}

func (s *webSession) acceptsCommand(kind platform.WebViewCommandKind) bool {
	switch s.phase {
	case webPhaseStarting, webPhaseReady:
		return true
	case webPhaseTerminated, webPhaseBrowserLost:
		return kind == platform.WebViewCmdNavigate || kind == platform.WebViewCmdReload
	default:
		return false
	}
}

func (s *webSession) transitionReady(expectedEpoch uint64) bool {
	if s.phase != webPhaseStarting || s.epoch != expectedEpoch {
		return false
	}
	s.phase = webPhaseReady
	s.pendingTerm = 0
	s.termDeferred = false
	return true
}

func (s *webSession) enterTerminated(browserLost bool) (termID uint64, notifyPost, cleanupPost, changed bool) {
	switch s.phase {
	case webPhaseStarting, webPhaseReady, webPhaseRecovering:
		prev := s.phase
		if prev == webPhaseStarting || browserLost {
			s.phase = webPhaseBrowserLost
		} else {
			s.phase = webPhaseTerminated
		}
		s.epoch++
		if s.pendingTerm == 0 {
			s.pendingTerm = s.epoch
			s.termDeferred = false
			return s.pendingTerm, true, false, true
		}
		repost := s.termDeferred
		s.termDeferred = false
		return s.pendingTerm, repost, false, true
	case webPhaseTerminated:
		if !browserLost {
			return 0, false, false, false
		}
		s.phase = webPhaseBrowserLost
		s.epoch++
		return 0, false, s.pendingTerm == 0, true
	default:
		return 0, false, false, false
	}
}

func (s *webSession) inspectPendingTerm(termID uint64) webTermStatus {
	if termID == 0 || s.pendingTerm != termID {
		return termStale
	}
	switch s.phase {
	case webPhaseRecovering:
		return termDefer
	case webPhaseTerminated, webPhaseBrowserLost:
		return termReady
	default:
		return termStale
	}
}

func (s *webSession) deferPendingTerm(termID uint64) {
	if s.inspectPendingTerm(termID) == termDefer {
		s.termDeferred = true
	}
}

func (s *webSession) completePendingTerm(termID uint64) bool {
	if s.inspectPendingTerm(termID) != termReady {
		return false
	}
	s.pendingTerm = 0
	s.termDeferred = false
	return true
}

func (s *webSession) beginRecovery() (uint64, bool) {
	if s.phase != webPhaseTerminated {
		return 0, false
	}
	s.phase = webPhaseRecovering
	s.epoch++
	return s.epoch, true
}

func (s *webSession) commitRecovery(recoverEpoch uint64) bool {
	if s.phase != webPhaseRecovering || s.epoch != recoverEpoch {
		return false
	}
	s.phase = webPhaseReady
	s.pendingTerm = 0
	s.termDeferred = false
	return true
}

func (s *webSession) rollbackRecovery(recoverEpoch uint64) (repostTermID uint64, ok bool) {
	if s.phase != webPhaseRecovering || s.epoch != recoverEpoch {
		return 0, false
	}
	s.phase = webPhaseTerminated
	s.epoch++
	if s.termDeferred {
		s.termDeferred = false
		return s.pendingTerm, true
	}
	return 0, true
}

func (s *webSession) beginRestart() bool {
	if s.phase != webPhaseBrowserLost {
		return false
	}
	s.phase = webPhaseStarting
	s.pendingTerm = 0
	s.termDeferred = false
	return true
}

func (s *webSession) enterFailed(expectedEpoch uint64) bool {
	if s.phase != webPhaseStarting || s.epoch != expectedEpoch {
		return false
	}
	s.phase = webPhaseFailed
	s.pendingTerm = 0
	s.termDeferred = false
	return true
}

func (s *webSession) enterDisposed() bool {
	if s.phase == webPhaseDisposed {
		return false
	}
	s.phase = webPhaseDisposed
	s.pendingTerm = 0
	s.termDeferred = false
	return true
}

func (s *webSession) bumpEpoch() uint64 {
	s.epoch++
	return s.epoch
}
