package platform

// ActiveIMESession returns the non-zero IME session token declared by ti, or 0
// when ti is nil, marked Secure, or has Session == 0 (never falls back to ID,
// D4676). macOS keeps Secure fields Drawn for HIToolbox secure input and Roman
// dead-key layouts (ADR-022 §3.2, D4679) rather than routing through this helper.
func ActiveIMESession(ti *TextInput) uint64 {
	if ti == nil || ti.Secure {
		return 0
	}
	return ti.Session
}

// QueryTextState performs a fail-closed, session-scoped TextState read via
// TextInputSessionReader. It returns (zero, false) when h is nil, session == 0,
// or h does not implement TextInputSessionReader (never falls back to
// sessionless Handler.TextState, D4676).
func QueryTextState(h Handler, session uint64) (TextState, bool) {
	if h == nil || session == 0 {
		return TextState{}, false
	}
	r, ok := h.(TextInputSessionReader)
	if !ok {
		return TextState{}, false
	}
	return r.TextStateFor(session)
}

// QueryTextRect performs a fail-closed, session-scoped TextRect read via
// TextInputSessionReader (never falls back to sessionless Handler.TextRect,
// D4676).
func QueryTextRect(h Handler, session uint64, start, end int) (x, y, w, hOut float32, ok bool) {
	if h == nil || session == 0 {
		return 0, 0, 0, 0, false
	}
	r, has := h.(TextInputSessionReader)
	if !has {
		return 0, 0, 0, 0, false
	}
	return r.TextRectFor(session, start, end)
}

// QueryTextIndexAt performs a fail-closed, session-scoped TextIndexAt read via
// TextInputSessionReader (never falls back to sessionless Handler.TextIndexAt,
// D4676).
func QueryTextIndexAt(h Handler, session uint64, x, y float32) int {
	if h == nil || session == 0 {
		return -1
	}
	r, ok := h.(TextInputSessionReader)
	if !ok {
		return -1
	}
	return r.TextIndexAtFor(session, x, y)
}

// QueryTextRectRange performs a fail-closed, session-scoped range geometry read
// via TextInputSessionRangeReader (never falls back to sessionless
// TextRectRangeHandler or Handler.TextRect, D4676).
func QueryTextRectRange(h Handler, session uint64, start, end int) (box Rect, first, last int, ok bool) {
	if h == nil || session == 0 {
		return Rect{}, 0, 0, false
	}
	r, has := h.(TextInputSessionRangeReader)
	if !has {
		return Rect{}, 0, 0, false
	}
	return r.TextRectRangeFor(session, start, end)
}

// ValidateIMECommitEvent verifies the D4676 session invariants on ev: Session
// must be non-zero, and when HasNextPreedit is true, NextPreedit.Session must
// match ev.Session.
func ValidateIMECommitEvent(ev IMECommitEvent) bool {
	if ev.Session == 0 {
		return false
	}
	if ev.HasNextPreedit && ev.NextPreedit.Session != ev.Session {
		return false
	}
	return true
}

// ValidateIMESelectEvent verifies that ev carries a non-zero session matching
// activeSession (D4676).
func ValidateIMESelectEvent(ev IMESelectEvent, activeSession uint64) bool {
	return activeSession != 0 && ev.Session == activeSession
}

// ValidateIMEBatchEditEvent atomically validates batch and every step against
// activeSession (D4676). A zero session, session mismatch on the batch or any
// step (including Commit.NextPreedit), or any unknown IMEBatchOpKind rejects
// the entire batch.
func ValidateIMEBatchEditEvent(batch IMEBatchEditEvent, activeSession uint64) bool {
	if activeSession == 0 || batch.Session != activeSession {
		return false
	}
	for i := range batch.Ops {
		op := &batch.Ops[i]
		switch op.Kind {
		case IMEBatchOpPreedit:
			if op.Preedit.Session != batch.Session {
				return false
			}
		case IMEBatchOpCommit:
			if op.Commit.Session != batch.Session || !ValidateIMECommitEvent(op.Commit) {
				return false
			}
		case IMEBatchOpSelect:
			if op.Select.Session != batch.Session {
				return false
			}
		default:
			return false
		}
	}
	return true
}
