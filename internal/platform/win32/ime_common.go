package win32

import "github.com/linuxsong/ambi/internal/platform"

type win32IMEAction uint8

const (
	win32IMENoop win32IMEAction = iota
	win32IMEPreedit
	win32IMECommit
)

type win32IMEPlan struct {
	action      win32IMEAction
	commit      platform.IMECommitEvent
	preedit     platform.PreeditEvent
	nextPreedit string
	nextCaret   int
}

type win32IMEOpFrame struct {
	session   uint64
	targetRev uint64
	muteEcho  bool
}

type win32IMECommitFrame struct {
	id              uint64
	session         uint64
	targetRev       uint64
	resultDelivered bool
}

type win32CharPositionResult struct {
	pt         point
	lineHeight uint32
	document   rect
}

// win32IMEHooks adapts OS/window callbacks for win32IMEState so the entire
// reentrant IMM32 state machine can execute deterministically without Windows
// syscalls (D4679).
type win32IMEHooks struct {
	isClosed       func() bool
	scale          func() float32
	enterUI        func()
	leaveUI        func()
	handler        func() platform.Handler
	createCaret    func() bool
	destroyCaret   func()
	placeIME       func()
	associateIC    func(enable bool)
	completeComp   func()
	notifyCancel   func(run func(notify func(), hasComp func() bool))
	clientToScreen func() point
	invalidateAX   func()
}

func (h win32IMEHooks) closed() bool {
	return h.isClosed != nil && h.isClosed()
}

func (h win32IMEHooks) scaleFactor() float32 {
	if h.scale != nil {
		return h.scale()
	}
	return 1
}

func (h win32IMEHooks) beginUI() {
	if h.enterUI != nil {
		h.enterUI()
	}
}

func (h win32IMEHooks) endUI() {
	if h.leaveUI != nil {
		h.leaveUI()
	}
}

func (h win32IMEHooks) uiHandler() platform.Handler {
	if h.handler != nil {
		return h.handler()
	}
	return nil
}

// win32IMEState is a window's side of the input method (IMM32). The window has
// its default input context only while a non-password text field is focused.
// Fields are grouped by lifecycle ownership and packed to avoid padding.
type win32IMEState struct {
	focused bool // The framework HWND, rather than a native child, has keyboard focus.
	enabled bool // the window has its input context
	field   bool // a text field is focused
	secure  bool // it is a password field
	started bool // between WM_IME_STARTCOMPOSITION and WM_IME_ENDCOMPOSITION
	// stale drops late messages of a composition the window ended itself
	// while the input method had not yet finished canceling it.
	stale bool
	caret bool // a hidden system caret marks the composition (Chinese input methods)

	id           string // optional accessibility semantic ID
	session      uint64 // process-wide monotonic non-zero IME session token (D4676)
	targetRev    uint64 // binding/lifecycle epoch for the active IME target
	textInputSeq uint64 // orthogonal SetTextInput entry sequence guarding reentrancy (D4679)
	nextCommitID uint64 // monotonic ID for activeCommit stack frames (D4679)

	spot         textSpot // where the focused field/caret is, as last told to IMM
	preedit      string   // the composition last reported to Handler.Preedit
	preeditCaret int
	activeOp     []win32IMEOpFrame     // attribution envelope stack for outbound IMM calls (D4676 P1-1)
	activeCommit []win32IMECommitFrame // nested commitCompositionWith frame stack (D4679)
}

// win32PreeditEvent wraps IMM32 composition text and byte caret into a
// structured PreeditEvent for a non-zero session (D4676).
func win32PreeditEvent(session uint64, s string, caret int) platform.PreeditEvent {
	if s == "" {
		return platform.PreeditEvent{Session: session}
	}
	return platform.PreeditEvent{
		Session:      session,
		Text:         s,
		SelStart:     caret,
		SelEnd:       caret,
		HasSelection: true,
	}
}

// win32PlanComposition computes the atomic Handler delivery for one
// WM_IME_COMPOSITION message, combining simultaneous GCS_RESULTSTR and
// GCS_COMPSTR payloads into a single IMECommitEvent with HasNextPreedit.
func win32PlanComposition(session uint64, hasResult bool, resultText string, hasComp bool, compText string, compCaret int, hadPreedit bool) win32IMEPlan {
	if hasResult {
		if resultText != "" {
			ev := platform.IMECommitEvent{
				Session:         session,
				FromComposition: true,
				Text:            resultText,
			}
			nextText, nextCaret := "", 0
			if hasComp && compText != "" {
				ev.HasNextPreedit = true
				ev.NextPreedit = win32PreeditEvent(session, compText, compCaret)
				nextText, nextCaret = compText, compCaret
			}
			return win32IMEPlan{
				action:      win32IMECommit,
				commit:      ev,
				nextPreedit: nextText,
				nextCaret:   nextCaret,
			}
		}
		if hasComp && compText != "" {
			return win32IMEPlan{
				action:      win32IMEPreedit,
				preedit:     win32PreeditEvent(session, compText, compCaret),
				nextPreedit: compText,
				nextCaret:   compCaret,
			}
		}
		if hadPreedit {
			return win32IMEPlan{
				action:  win32IMEPreedit,
				preedit: platform.PreeditEvent{Session: session},
			}
		}
		return win32IMEPlan{action: win32IMENoop}
	}
	if hasComp {
		return win32IMEPlan{
			action:      win32IMEPreedit,
			preedit:     win32PreeditEvent(session, compText, compCaret),
			nextPreedit: compText,
			nextCaret:   compCaret,
		}
	}
	return win32IMEPlan{
		action:  win32IMEPreedit,
		preedit: platform.PreeditEvent{Session: session},
	}
}

type win32SessionResetKind uint8

const (
	win32SessionKeep win32SessionResetKind = iota
	win32SessionChanged
)

// win32SessionResetKindFor classifies whether SetTextInput(ti) changes the
// active non-zero IME session (D4676). Session == 0 never falls back to ID.
func win32SessionResetKindFor(curSession uint64, curSecure bool, ti *platform.TextInput) win32SessionResetKind {
	nextSession := platform.ActiveIMESession(ti)
	nextSecure := ti != nil && ti.Secure
	if nextSession != curSession || nextSecure != curSecure {
		return win32SessionChanged
	}
	return win32SessionKeep
}

func (s *win32IMEState) withIMEOp(session, targetRev uint64, muteEcho bool, fn func()) {
	s.activeOp = append(s.activeOp, win32IMEOpFrame{
		session:   session,
		targetRev: targetRev,
		muteEcho:  muteEcho,
	})
	defer func() {
		if n := len(s.activeOp); n > 0 {
			s.activeOp = s.activeOp[:n-1]
		}
	}()
	fn()
}

func (s *win32IMEState) pushActiveCommit(session, targetRev uint64) uint64 {
	s.nextCommitID++
	id := s.nextCommitID
	s.activeCommit = append(s.activeCommit, win32IMECommitFrame{
		id:        id,
		session:   session,
		targetRev: targetRev,
	})
	return id
}

func (s *win32IMEState) popActiveCommit(id uint64) bool {
	for i := len(s.activeCommit) - 1; i >= 0; i-- {
		if s.activeCommit[i].id == id {
			delivered := s.activeCommit[i].resultDelivered
			s.activeCommit = append(s.activeCommit[:i], s.activeCommit[i+1:]...)
			return delivered
		}
	}
	return false
}

// markActiveCommitDelivered broadcasts result delivery to every active commit
// frame matching (session, targetRev) so nested commits targeting the same
// session never duplicate fallback commits (D4679).
func (s *win32IMEState) markActiveCommitDelivered(session, targetRev uint64) {
	for i := range s.activeCommit {
		if s.activeCommit[i].session == session && s.activeCommit[i].targetRev == targetRev {
			s.activeCommit[i].resultDelivered = true
		}
	}
}

func (s *win32IMEState) matchesTarget(closed bool, snapSession, snapRev uint64) bool {
	return !closed && s.focused && s.enabled &&
		snapSession != 0 && s.session == snapSession && s.targetRev == snapRev
}

// ownsLocalState reports whether the window still owns the active, focused,
// enabled, non-stale IME target captured as (snapSession, snapRev) (D4676 P1-1).
func (s *win32IMEState) ownsLocalState(closed bool, snapSession, snapRev uint64) bool {
	return !s.stale && s.matchesTarget(closed, snapSession, snapRev)
}

func (s *win32IMEState) muted() bool {
	n := len(s.activeOp)
	return n > 0 && s.activeOp[n-1].muteEcho
}

func (s *win32IMEState) resolveEnvelope(closed bool) (win32IMEOpFrame, bool) {
	if n := len(s.activeOp); n > 0 {
		top := s.activeOp[n-1]
		if top.muteEcho || top.session == 0 {
			return win32IMEOpFrame{}, false
		}
		return top, true
	}
	if !s.matchesTarget(closed, s.session, s.targetRev) {
		return win32IMEOpFrame{}, false
	}
	return win32IMEOpFrame{session: s.session, targetRev: s.targetRev}, true
}

func (s *win32IMEState) composing() bool {
	return s.started || s.preedit != ""
}

func (s *win32IMEState) ensureCaret(h win32IMEHooks) {
	if !s.caret && h.createCaret != nil && h.createCaret() {
		s.caret = true
	}
}

func (s *win32IMEState) clearCaret(h win32IMEHooks) {
	if s.caret {
		s.caret = false
		if h.destroyCaret != nil {
			h.destroyCaret()
		}
	}
}

func (s *win32IMEState) wmIMEStartComposition(h win32IMEHooks) {
	env, ok := s.resolveEnvelope(h.closed())
	if !ok || !s.matchesTarget(h.closed(), env.session, env.targetRev) {
		return
	}
	s.started, s.stale = true, false
	s.ensureCaret(h)
	if h.placeIME != nil {
		h.placeIME()
	}
}

func (s *win32IMEState) wmIMEEndComposition(h win32IMEHooks) {
	if h.closed() {
		return
	}
	if env, ok := s.resolveEnvelope(false); ok && s.matchesTarget(false, env.session, env.targetRev) {
		wasStale := s.stale
		s.started, s.stale = false, false
		s.clearCaret(h)
		if s.preedit == "" {
			return
		}
		if !wasStale && s.ownsLocalState(h.closed(), env.session, env.targetRev) {
			s.setPreedit("", 0, h)
			return
		}
		if s.matchesTarget(h.closed(), env.session, env.targetRev) {
			s.preedit, s.preeditCaret = "", 0
		}
		return
	}
	// Outside a live focused/enabled envelope, permit clearing started/stale
	// only when no stale muted or foreign-target activeOp frame is active
	// (while preserving same-target live muted dropCompositionSilent cleanup, D4679).
	if n := len(s.activeOp); n > 0 {
		top := s.activeOp[n-1]
		sameLiveMuted := top.muteEcho && s.matchesTarget(false, top.session, top.targetRev)
		if !sameLiveMuted {
			return
		}
	}
	s.started, s.stale = false, false
	s.clearCaret(h)
	s.preedit, s.preeditCaret = "", 0
}

// applyIMEComposition atomically delivers a WM_IME_COMPOSITION payload
// (GCS_RESULTSTR, GCS_COMPSTR, or cancel) through win32PlanComposition and
// reports whether the focused field still owns the session afterward.
func (s *win32IMEState) applyIMEComposition(
	hasResult bool, resultText string,
	hasComp bool, compText string, compCaret int,
	h win32IMEHooks,
) bool {
	env, ok := s.resolveEnvelope(h.closed())
	if !ok || !s.ownsLocalState(h.closed(), env.session, env.targetRev) {
		return false
	}
	plan := win32PlanComposition(env.session, hasResult, resultText, hasComp, compText, compCaret, s.preedit != "")
	switch plan.action {
	case win32IMENoop:
	case win32IMECommit:
		s.markActiveCommitDelivered(env.session, env.targetRev)
		s.preedit, s.preeditCaret = plan.nextPreedit, plan.nextCaret
		if ui := h.uiHandler(); ui != nil {
			h.beginUI()
			ui.IMECommit(plan.commit)
			h.endUI()
		}
	case win32IMEPreedit:
		s.deliverPreedit(plan.nextPreedit, plan.nextCaret, plan.preedit, h)
	}
	return s.ownsLocalState(h.closed(), env.session, env.targetRev)
}

func (s *win32IMEState) deliverPreedit(text string, caret int, ev platform.PreeditEvent, h win32IMEHooks) {
	if h.closed() || (text == s.preedit && caret == s.preeditCaret) {
		return
	}
	s.preedit, s.preeditCaret = text, caret
	if ui := h.uiHandler(); ui != nil {
		h.beginUI()
		ui.Preedit(ev)
		h.endUI()
	}
}

func (s *win32IMEState) setPreedit(text string, caret int, h win32IMEHooks) {
	s.deliverPreedit(text, caret, win32PreeditEvent(s.session, text, caret), h)
}

func (s *win32IMEState) commitCompositionForSession(session uint64, h win32IMEHooks) {
	if !s.ownsLocalState(h.closed(), session, s.targetRev) {
		return
	}
	s.commitCompositionWith(
		func() {
			if h.completeComp != nil {
				h.completeComp()
			}
		},
		func() { s.cancelComposition(h) },
		h,
	)
}

func (s *win32IMEState) commitCompositionWith(complete, cancel func(), h win32IMEHooks) {
	if !s.composing() {
		return
	}
	snapSession, snapRev := s.session, s.targetRev
	if !s.ownsLocalState(h.closed(), snapSession, snapRev) {
		return
	}
	commitID := s.pushActiveCommit(snapSession, snapRev)
	var delivered bool
	func() {
		defer func() { delivered = s.popActiveCommit(commitID) }()
		s.withIMEOp(snapSession, snapRev, false, complete)
	}()
	if !s.ownsLocalState(h.closed(), snapSession, snapRev) {
		return
	}
	if !delivered && s.preedit != "" {
		s.fallbackCommitPreedit(snapSession, snapRev, cancel, h)
		return
	}
	if s.preedit == "" && s.started {
		s.withIMEOp(snapSession, snapRev, true, cancel)
	}
}

func (s *win32IMEState) fallbackCommitPreedit(snapSession, snapRev uint64, cancel func(), h win32IMEHooks) {
	pre := s.preedit
	s.preedit, s.preeditCaret = "", 0
	if pre = sanitizeText(pre); pre != "" {
		s.markActiveCommitDelivered(snapSession, snapRev)
		if ui := h.uiHandler(); ui != nil {
			h.beginUI()
			ui.IMECommit(platform.IMECommitEvent{
				Session:         snapSession,
				FromComposition: true,
				Text:            pre,
			})
			h.endUI()
		}
	} else if ui := h.uiHandler(); ui != nil {
		h.beginUI()
		ui.Preedit(platform.PreeditEvent{Session: snapSession})
		h.endUI()
	}
	if !s.ownsLocalState(h.closed(), snapSession, snapRev) {
		return
	}
	s.withIMEOp(snapSession, snapRev, true, cancel)
	if s.matchesTarget(h.closed(), snapSession, snapRev) {
		s.stale = true
	}
}

func (s *win32IMEState) dropCompositionSilentWith(cancel func()) {
	if !s.composing() {
		return
	}
	snapSession, snapRev := s.session, s.targetRev
	s.preedit, s.preeditCaret = "", 0
	s.withIMEOp(snapSession, snapRev, true, cancel)
}

func (s *win32IMEState) cancelComposition(h win32IMEHooks) {
	snapSession, snapRev := s.session, s.targetRev
	s.started, s.stale = false, false
	s.clearCaret(h)
	if h.notifyCancel == nil {
		return
	}
	h.notifyCancel(func(notify func(), hasComp func() bool) {
		s.withIMEOp(snapSession, snapRev, true, notify)
		if !h.closed() && (s.targetRev == snapRev || !s.composing()) && hasComp() {
			s.stale = true
		}
	})
}

func (s *win32IMEState) releaseIME(h win32IMEHooks) {
	oldSession, oldRev := s.session, s.targetRev
	hadComp := s.composing() || s.stale
	s.targetRev++
	s.session, s.field = 0, false
	s.preedit, s.preeditCaret = "", 0
	s.withIMEOp(oldSession, oldRev, true, func() {
		if hadComp {
			s.cancelComposition(h)
		}
		s.clearCaret(h)
		if s.enabled {
			s.enabled = false
			if h.associateIC != nil {
				h.associateIC(false)
			}
		}
	})
}

func (s *win32IMEState) resolveQueryCharCaret(charPos uint32, session, targetRev uint64, scale float32, h win32IMEHooks) (rect, bool) {
	c := s.spot.caretRect(scale)
	ui := h.uiHandler()
	h.beginUI()
	defer h.endUI()
	st, ok := platform.QueryTextState(ui, session)
	if !s.ownsLocalState(h.closed(), session, targetRev) {
		return rect{}, false
	}
	if !ok {
		return c, true
	}
	at, ok := markedOffset(st, int(charPos))
	if !ok {
		return c, true
	}
	x, y, _, height, ok := platform.QueryTextRect(ui, session, at, at)
	if !s.ownsLocalState(h.closed(), session, targetRev) {
		return rect{}, false
	}
	if ok && height > 0 {
		c = caretBox(x, y, height, scale)
	}
	return c, true
}

func (s *win32IMEState) queryCharPosition(charPos uint32, h win32IMEHooks) (win32CharPositionResult, bool) {
	env, ok := s.resolveEnvelope(h.closed())
	if !ok || !s.ownsLocalState(h.closed(), env.session, env.targetRev) {
		return win32CharPositionResult{}, false
	}
	scale := h.scaleFactor()
	c, ok := s.resolveQueryCharCaret(charPos, env.session, env.targetRev, scale, h)
	if !ok {
		return win32CharPositionResult{}, false
	}
	var origin point
	if h.clientToScreen != nil {
		origin = h.clientToScreen()
	}
	if !s.ownsLocalState(h.closed(), env.session, env.targetRev) {
		return win32CharPositionResult{}, false
	}
	doc := s.spot.fieldRect(scale)
	return win32CharPositionResult{
		pt:         point{origin.x + c.left, origin.y + c.top},
		lineHeight: uint32(c.height()),
		document:   rect{origin.x + doc.left, origin.y + doc.top, origin.x + doc.right, origin.y + doc.bottom},
	}, true
}

func (s *win32IMEState) setTextInput(ti *platform.TextInput, h win32IMEHooks) {
	if h.closed() {
		return
	}
	s.textInputSeq++
	seq := s.textInputSeq
	id, secure := "", false
	session := platform.ActiveIMESession(ti)
	if ti != nil {
		id, secure = ti.ID, ti.Secure
	}
	field := session != 0
	var spot textSpot
	if field {
		spot = spotOf(ti)
	}
	if win32SessionResetKindFor(s.session, s.secure, ti) == win32SessionChanged {
		oldSession, oldRev := s.session, s.targetRev
		s.targetRev++
		s.field, s.session = false, 0
		s.withIMEOp(oldSession, oldRev, true, func() {
			s.dropCompositionSilentWith(func() { s.cancelComposition(h) })
		})
		if h.closed() || s.textInputSeq != seq {
			return
		}
	}
	s.field, s.id, s.session, s.secure = field, id, session, secure
	changed := s.syncIMEContext(h)
	if h.closed() || s.textInputSeq != seq {
		return
	}
	if field && !secure && (changed || spot != s.spot) {
		s.spot = spot
		if h.placeIME != nil {
			h.placeIME()
		}
		if h.closed() || s.textInputSeq != seq {
			return
		}
	}
	if h.invalidateAX != nil {
		h.invalidateAX()
	}
}

func (s *win32IMEState) syncIMEContext(h win32IMEHooks) bool {
	enabled := s.focused && s.session != 0 && !s.secure
	if enabled == s.enabled {
		return false
	}
	if !enabled {
		oldSession, oldRev := s.session, s.targetRev
		s.targetRev++
		s.enabled = false
		s.withIMEOp(oldSession, oldRev, true, func() {
			if h.associateIC != nil {
				h.associateIC(false)
			}
		})
		return true
	}
	s.targetRev++
	s.enabled = true
	newSession, newRev := s.session, s.targetRev
	s.withIMEOp(newSession, newRev, false, func() {
		if h.associateIC != nil {
			h.associateIC(true)
		}
	})
	return true
}
