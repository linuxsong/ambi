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
