package agentserver

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

const (
	maxWaiterResolvePasses = 64
	maxClosedWaiterPasses  = 1024

	waiterDrainIdle   uint8 = 0
	waiterDrainNormal uint8 = 1
	waiterDrainClosed uint8 = 2
)

type waiter struct {
	afterRev       uint64
	afterGen       uint64
	idle           bool
	tasks          bool
	execSettlement bool
	session        *session
	timer          *time.Timer
	done           func(rev uint64, timedOut bool)
	resolved       bool
}

func (wt *waiter) stopResolved() {
	if wt.resolved {
		return
	}
	wt.resolved = true
	if wt.timer != nil {
		wt.timer.Stop()
		wt.timer = nil
	}
	if wt.execSettlement && wt.session != nil && wt.session.pendingExecWaiters > 0 {
		wt.session.pendingExecWaiters--
	}
}

type windowWaiters struct {
	waiters []*waiter
	drain   uint8
}

func (s *Server) ensureWindowWaiters(id uint64) *windowWaiters {
	if s.waiters == nil {
		s.waiters = make(map[uint64]*windowWaiters)
	}
	ws := s.waiters[id]
	if ws == nil {
		ws = &windowWaiters{}
		s.waiters[id] = ws
	}
	return ws
}

func (s *Server) addWaiter(w corebridge.AgentWindow, wt *waiter, timeout time.Duration) {
	id := w.Info().InstanceID
	if id == 0 {
		wt.done(w.WaitState().SemRev, false)
		return
	}
	if s.draining && !s.phase1WaitersActive && wt.execSettlement {
		wt.resolved = true
		if wt.session == nil || !wt.session.closed.Load() {
			wt.done(w.WaitState().SemRev, false)
		}
		return
	}
	ws := s.ensureWindowWaiters(id)
	if !wt.resolved && wt.execSettlement && wt.session != nil {
		wt.session.pendingExecWaiters++
	}
	ws.waiters = append(ws.waiters, wt)
	s.drainWaiters(id, ws, w, false)
	if wt.resolved || timeout <= 0 {
		return
	}
	wt.timer = time.AfterFunc(timeout, func() {
		_ = s.app.Post(func() {
			s.onWaiterTimeout(id, w, wt)
		})
	})
}

func (s *Server) onWaiterTimeout(id uint64, w corebridge.AgentWindow, wt *waiter) {
	if wt.resolved {
		return
	}
	wt.stopResolved()
	if ws := s.waiters[id]; ws != nil {
		removeWaiter(ws, wt)
		s.pruneWindowWaiters(id, ws)
	}
	if wt.session != nil && wt.session.closed.Load() {
		return
	}
	wt.done(w.WaitState().SemRev, true)
	if wt.execSettlement && wt.session != nil {
		s.maybeAdvanceSessionDrain(wt.session)
	}
}

func removeWaiter(ws *windowWaiters, target *waiter) {
	for i, wt := range ws.waiters {
		if wt == target {
			ws.waiters = slices.Delete(ws.waiters, i, i+1)
			return
		}
	}
}

func (s *Server) removeSessionWaiters(sess *session) {
	for id, ws := range s.waiters {
		if len(ws.waiters) == 0 {
			s.pruneWindowWaiters(id, ws)
			continue
		}
		keep := ws.waiters[:0]
		for _, wt := range ws.waiters {
			if wt.session == sess {
				wt.stopResolved()
				continue
			}
			keep = append(keep, wt)
		}
		clear(ws.waiters[len(keep):])
		ws.waiters = keep
		s.pruneWindowWaiters(id, ws)
	}
}

func clearWaiters(ws *windowWaiters) {
	for _, wt := range ws.waiters {
		wt.stopResolved()
	}
	clear(ws.waiters)
	ws.waiters = nil
}

func (s *Server) pruneWindowWaiters(id uint64, ws *windowWaiters) {
	if ws.drain == waiterDrainIdle && len(ws.waiters) == 0 {
		delete(s.waiters, id)
	}
}

func waiterReadyNow(st corebridge.AgentWindowWaitState, wt *waiter) bool {
	if st.Closed {
		return true
	}
	if st.WaiterGated {
		return false
	}
	idle := st.Stable && st.BusyTasks == 0
	settled := !wt.idle || (wt.tasks && idle) || (!wt.tasks && st.Stable) ||
		(wt.afterGen > 0 && st.HasPresented && st.PresentedGen >= wt.afterGen)
	return (wt.afterRev == 0 || st.SemRev > wt.afterRev) && settled
}

func (s *Server) drainWaiters(id uint64, ws *windowWaiters, w corebridge.AgentWindow, onClose bool) {
	prev := ws.drain
	if !onClose && prev != waiterDrainIdle {
		return
	}
	if onClose && prev == waiterDrainClosed {
		return
	}
	if onClose || w.WaitState().Closed {
		ws.drain = waiterDrainClosed
	} else {
		ws.drain = waiterDrainNormal
	}
	defer func() {
		ws.drain = prev
		s.pruneWindowWaiters(id, ws)
	}()

	if ws.drain == waiterDrainClosed {
		s.drainWaitersClosed(id, ws, w)
		return
	}
	s.drainWaitersNormal(id, ws, w)
}

func (s *Server) drainWaitersClosed(id uint64, ws *windowWaiters, w corebridge.AgentWindow) {
	ws.drain = waiterDrainClosed
	for range maxClosedWaiterPasses {
		if len(ws.waiters) == 0 {
			return
		}
		roundEnd := len(ws.waiters)
		for i := 0; i < roundEnd && len(ws.waiters) > 0; i++ {
			wt := ws.waiters[0]
			ws.waiters = slices.Delete(ws.waiters, 0, 1)
			if wt.resolved {
				continue
			}
			if wt.session != nil && wt.session.closed.Load() {
				wt.stopResolved()
				continue
			}
			wt.stopResolved()
			wt.done(w.WaitState().SemRev, false)
			if wt.execSettlement && wt.session != nil {
				s.maybeAdvanceSessionDrain(wt.session)
			}
		}
	}
	s.continueOrClearWaiters(id, ws, w, true)
}

func (s *Server) drainWaitersNormal(id uint64, ws *windowWaiters, w corebridge.AgentWindow) {
	for range maxWaiterResolvePasses {
		if len(ws.waiters) == 0 {
			return
		}
		st := w.WaitState()
		if st.Closed {
			s.drainWaitersClosed(id, ws, w)
			return
		}
		if !st.WaitersReady {
			return
		}
		if !s.runWaiterRound(ws, w) {
			return
		}
	}
	if w.WaitState().Closed {
		s.drainWaitersClosed(id, ws, w)
		return
	}
	s.continueOrClearWaiters(id, ws, w, false)
}

func (s *Server) runWaiterRound(ws *windowWaiters, w corebridge.AgentWindow) bool {
	roundEnd := len(ws.waiters)
	dispatched := false
	for i := 0; i < roundEnd; {
		st := w.WaitState()
		if st.Closed || !st.WaitersReady {
			return true
		}
		roundEnd = min(roundEnd, len(ws.waiters))
		if i >= roundEnd {
			break
		}
		wt := ws.waiters[i]
		if wt.resolved || (wt.session != nil && wt.session.closed.Load()) {
			wt.stopResolved()
			ws.waiters = slices.Delete(ws.waiters, i, i+1)
			roundEnd--
			continue
		}
		if !waiterReadyNow(st, wt) {
			i++
			continue
		}
		ws.waiters = slices.Delete(ws.waiters, i, i+1)
		roundEnd--
		dispatched = true
		wt.stopResolved()
		wt.done(st.SemRev, false)
		if wt.execSettlement && wt.session != nil {
			s.maybeAdvanceSessionDrain(wt.session)
		}
	}
	return dispatched
}

func (s *Server) continueOrClearWaiters(id uint64, ws *windowWaiters, w corebridge.AgentWindow, onClose bool) {
	if len(ws.waiters) == 0 {
		return
	}
	if !s.app.Alive() {
		clearWaiters(ws)
		return
	}
	posted := s.app.Post(func() {
		cur := s.waiters[id]
		if cur == nil || cur != ws {
			return
		}
		s.drainWaiters(id, cur, w, onClose)
	})
	if !posted {
		clearWaiters(ws)
	}
}

func waitTimeoutMessage(w corebridge.AgentWindow, wt *waiter, rev uint64, timeout time.Duration) string {
	st := w.WaitState()
	var why []string
	if wt.afterRev != 0 && rev <= wt.afterRev {
		why = append(why, fmt.Sprintf("rev is still %d (waiting for > %d)", rev, wt.afterRev))
	}
	if wt.idle && !st.Stable {
		why = append(why, "frames are still pending (the UI keeps changing)")
	}
	if wt.tasks && st.BusyTasks > 0 {
		why = append(why, fmt.Sprintf("%d background task(s) (Handle.Go, Cx.Task, image sources, clipboard images) still running; "+
			"the app is not stuck: wait with stable instead of idle to observe it meanwhile", st.BusyTasks))
	}
	if len(why) == 0 {
		why = append(why, "condition not met")
	}
	return fmt.Sprintf("after %v at rev %d: %s", timeout, rev, strings.Join(why, "; "))
}
