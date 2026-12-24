package win32

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWebEventMatrixComplete(t *testing.T) {
	want := [4][7]webEventAction{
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
	for p := webEventLifecycle; p <= webEventActiveOnly; p++ {
		for ph := webPhaseStarting; ph <= webPhaseDisposed; ph++ {
			s := webSession{phase: ph}
			if got := s.eventAction(p); got != want[p][ph] {
				t.Fatalf("eventAction(policy=%d, phase=%d) = %d, want %d", p, ph, got, want[p][ph])
			}
		}
	}
}

func TestWebSessionPredicatesAndCommands(t *testing.T) {
	phases := []struct {
		phase       webHostPhase
		mounted     bool
		allowAll    bool
		allowResume bool
	}{
		{webPhaseStarting, false, true, true},
		{webPhaseReady, true, true, true},
		{webPhaseTerminated, true, false, true},
		{webPhaseRecovering, true, false, false},
		{webPhaseBrowserLost, false, false, true},
		{webPhaseFailed, false, false, false},
		{webPhaseDisposed, false, false, false},
	}
	for _, tc := range phases {
		s := webSession{phase: tc.phase, epoch: 7}
		if s.isStarting() != (tc.phase == webPhaseStarting) ||
			s.isReady() != (tc.phase == webPhaseReady) ||
			s.isTerminated() != (tc.phase == webPhaseTerminated) ||
			s.isRecovering() != (tc.phase == webPhaseRecovering) ||
			s.isBrowserLost() != (tc.phase == webPhaseBrowserLost) ||
			s.isFailed() != (tc.phase == webPhaseFailed) ||
			s.isDisposed() != (tc.phase == webPhaseDisposed) ||
			s.hasMountedView() != tc.mounted {
			t.Fatalf("predicate mismatch for phase %d", tc.phase)
		}
		if !s.matches(7) || s.matches(8) {
			t.Fatalf("matches mismatch for phase %d", tc.phase)
		}
		if s.matchesStarting(7) != (tc.phase == webPhaseStarting) || s.matchesStarting(8) {
			t.Fatalf("matchesStarting mismatch for phase %d", tc.phase)
		}
		if s.matchesReady(7) != (tc.phase == webPhaseReady) || s.matchesReady(8) {
			t.Fatalf("matchesReady mismatch for phase %d", tc.phase)
		}
		if s.canOpenMenu(7) != (tc.phase == webPhaseReady) || s.canOpenMenu(8) {
			t.Fatalf("canOpenMenu mismatch for phase %d", tc.phase)
		}
		if s.acceptsCommand(platform.WebViewCmdEval) != tc.allowAll ||
			s.acceptsCommand(platform.WebViewCmdNavigate) != tc.allowResume ||
			s.acceptsCommand(platform.WebViewCmdReload) != tc.allowResume {
			t.Fatalf("acceptsCommand mismatch for phase %d", tc.phase)
		}
	}
}

func TestWebSessionLifecycleTransitions(t *testing.T) {
	// Starting -> Ready -> Terminated -> Recovering -> Commit -> Ready.
	var s webSession
	if s.transitionReady(1) {
		t.Fatal("transitionReady accepted wrong epoch")
	}
	if !s.transitionReady(0) || !s.isReady() || s.epoch != 0 {
		t.Fatalf("transitionReady(0) failed: %+v", s)
	}
	if s.transitionReady(0) {
		t.Fatal("transitionReady succeeded outside Starting")
	}

	termID, notify, cleanup, changed := s.enterTerminated(false)
	if termID != 1 || !notify || cleanup || !changed || !s.isTerminated() || s.epoch != 1 || s.pendingTerm != 1 {
		t.Fatalf("enterTerminated(false) = (%d,%v,%v,%v) state=%+v", termID, notify, cleanup, changed, s)
	}
	// Duplicate renderer exit in Terminated is a no-op.
	if id, n, c, ch := s.enterTerminated(false); id != 0 || n || c || ch {
		t.Fatalf("duplicate renderer exit mutated state: (%d,%v,%v,%v) state=%+v", id, n, c, ch, s)
	}
	if got := s.inspectPendingTerm(0); got != termStale {
		t.Fatalf("inspectPendingTerm(0) = %d, want termStale", got)
	}
	if got := s.inspectPendingTerm(termID); got != termReady {
		t.Fatalf("inspectPendingTerm(termID) = %d, want termReady", got)
	}

	// Recovery defers pendingTerm without spinning; rollback reposts exactly once.
	recEpoch, ok := s.beginRecovery()
	if !ok || recEpoch != 2 || !s.isRecovering() || s.pendingTerm != termID {
		t.Fatalf("beginRecovery = (%d,%v) state=%+v", recEpoch, ok, s)
	}
	if _, ok := s.beginRecovery(); ok {
		t.Fatal("beginRecovery succeeded twice")
	}
	if got := s.inspectPendingTerm(termID); got != termDefer {
		t.Fatalf("inspectPendingTerm during recovery = %d, want termDefer", got)
	}
	s.deferPendingTerm(termID)
	if !s.termDeferred {
		t.Fatal("deferPendingTerm did not arm termDeferred")
	}
	s.deferPendingTerm(termID + 99) // stale ID ignored
	if s.commitRecovery(recEpoch - 1) {
		t.Fatal("commitRecovery accepted wrong epoch")
	}
	if _, ok := s.rollbackRecovery(recEpoch - 1); ok {
		t.Fatal("rollbackRecovery accepted wrong epoch")
	}
	repostID, ok := s.rollbackRecovery(recEpoch)
	if !ok || repostID != termID || !s.isTerminated() || s.epoch != 3 || s.termDeferred || s.pendingTerm != termID {
		t.Fatalf("rollbackRecovery(deferred) = (%d,%v) state=%+v", repostID, ok, s)
	}

	// Rollback when termDeferred is false does not repost.
	recEpoch2, ok := s.beginRecovery()
	if !ok || recEpoch2 != 4 {
		t.Fatalf("second beginRecovery = (%d,%v) state=%+v", recEpoch2, ok, s)
	}
	repostID, ok = s.rollbackRecovery(recEpoch2)
	if !ok || repostID != 0 || !s.isTerminated() || s.epoch != 5 {
		t.Fatalf("rollbackRecovery(not deferred) = (%d,%v) state=%+v", repostID, ok, s)
	}

	// Recovery followed by commit clears pendingTerm and termDeferred.
	recEpoch3, ok := s.beginRecovery()
	if !ok || recEpoch3 != 6 {
		t.Fatalf("third beginRecovery = (%d,%v) state=%+v", recEpoch3, ok, s)
	}
	s.deferPendingTerm(termID)
	if !s.commitRecovery(recEpoch3) || !s.isReady() || s.epoch != 6 || s.pendingTerm != 0 || s.termDeferred {
		t.Fatalf("commitRecovery failed: %+v", s)
	}
	if s.completePendingTerm(termID) {
		t.Fatal("completePendingTerm succeeded after commitRecovery")
	}
}

func TestWebSessionDeferredTerminationAndBrowserLost(t *testing.T) {
	// Reentrant termination during Recovering reposts once iff termDeferred was armed.
	for _, tc := range []struct {
		name        string
		deferFirst  bool
		browserLost bool
		wantPhase   webHostPhase
		wantNotify  bool
	}{
		{"renderer-deferred", true, false, webPhaseTerminated, true},
		{"renderer-not-deferred", false, false, webPhaseTerminated, false},
		{"browserlost-deferred", true, true, webPhaseBrowserLost, true},
		{"browserlost-not-deferred", false, true, webPhaseBrowserLost, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := webSession{phase: webPhaseReady, epoch: 1}
			termID, notify, _, _ := s.enterTerminated(false)
			if !notify || termID != 2 {
				t.Fatalf("setup enterTerminated = (%d,%v)", termID, notify)
			}
			if _, ok := s.beginRecovery(); !ok {
				t.Fatal("setup beginRecovery failed")
			}
			if tc.deferFirst {
				s.deferPendingTerm(termID)
			}
			id, repost, cleanup, changed := s.enterTerminated(tc.browserLost)
			if id != termID || repost != tc.wantNotify || cleanup || !changed ||
				s.phase != tc.wantPhase || s.termDeferred || s.pendingTerm != termID {
				t.Fatalf("reentrant enterTerminated = (%d,%v,%v,%v) state=%+v", id, repost, cleanup, changed, s)
			}
		})
	}

	// BrowserLost upgrade from Terminated: cleanupPost is true iff pendingTerm == 0.
	s := webSession{phase: webPhaseReady, epoch: 1}
	termID, _, _, _ := s.enterTerminated(false)
	if id, n, c, ch := s.enterTerminated(true); id != 0 || n || c || !ch || !s.isBrowserLost() || s.pendingTerm != termID {
		t.Fatalf("upgrade while pendingTerm!=0 = (%d,%v,%v,%v) state=%+v", id, n, c, ch, s)
	}
	if !s.completePendingTerm(termID) || s.pendingTerm != 0 {
		t.Fatalf("completePendingTerm failed after upgrade: %+v", s)
	}
	if s.completePendingTerm(termID) {
		t.Fatal("completePendingTerm succeeded twice")
	}
	// Another browserLost while already BrowserLost is a no-op.
	if id, n, c, ch := s.enterTerminated(true); id != 0 || n || c || ch {
		t.Fatalf("duplicate BrowserLost mutated state: (%d,%v,%v,%v)", id, n, c, ch)
	}

	// Completed pendingTerm then upgrade to BrowserLost requests cleanup-only post.
	s2 := webSession{phase: webPhaseReady, epoch: 1}
	termID2, _, _, _ := s2.enterTerminated(false)
	if !s2.completePendingTerm(termID2) {
		t.Fatal("completePendingTerm(s2) failed")
	}
	if id, n, c, ch := s2.enterTerminated(true); id != 0 || n || !c || !ch || !s2.isBrowserLost() {
		t.Fatalf("upgrade after completion = (%d,%v,%v,%v) state=%+v", id, n, c, ch, s2)
	}

	// Starting -> renderer loss escalates directly to BrowserLost.
	var starting webSession
	termStart, n, c, ch := starting.enterTerminated(false)
	if termStart != 1 || !n || c || !ch || !starting.isBrowserLost() {
		t.Fatalf("starting termination = (%d,%v,%v,%v) state=%+v", termStart, n, c, ch, starting)
	}
	if starting.inspectPendingTerm(termStart) != termReady {
		t.Fatalf("expected termReady for BrowserLost, got %d", starting.inspectPendingTerm(termStart))
	}
	if !starting.beginRestart() || starting.phase != webPhaseStarting || starting.epoch != 1 || starting.pendingTerm != 0 || starting.termDeferred {
		t.Fatalf("beginRestart failed: %+v", starting)
	}
	if starting.beginRestart() {
		t.Fatal("beginRestart succeeded outside BrowserLost")
	}
	if starting.enterFailed(starting.epoch + 1) {
		t.Fatal("enterFailed accepted wrong epoch")
	}
	if !starting.enterFailed(starting.epoch) || !starting.isFailed() {
		t.Fatalf("enterFailed failed: %+v", starting)
	}
	if id, n, c, ch := starting.enterTerminated(true); id != 0 || n || c || ch {
		t.Fatalf("Failed entered terminated: (%d,%v,%v,%v)", id, n, c, ch)
	}
	if next := starting.bumpEpoch(); next != 2 || starting.epoch != 2 || !starting.isFailed() {
		t.Fatalf("bumpEpoch = %d state=%+v", next, starting)
	}
	if !starting.enterDisposed() || !starting.isDisposed() || starting.pendingTerm != 0 || starting.termDeferred {
		t.Fatalf("enterDisposed failed: %+v", starting)
	}
	if starting.enterDisposed() {
		t.Fatal("enterDisposed succeeded twice")
	}
	readyStale := webSession{phase: webPhaseReady, pendingTerm: 5}
	if got := readyStale.inspectPendingTerm(5); got != termStale {
		t.Fatalf("inspectPendingTerm on Ready = %d, want termStale", got)
	}
	if starting.inspectPendingTerm(1) != termStale {
		t.Fatal("Disposed must treat pendingTerm as stale")
	}
}
