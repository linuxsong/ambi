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
// structured PreeditEvent (D4672).
func win32PreeditEvent(s string, caret int) platform.PreeditEvent {
	if s == "" {
		return platform.PreeditEvent{}
	}
	return platform.PreeditEvent{
		Text:         s,
		SelStart:     caret,
		SelEnd:       caret,
		HasSelection: true,
	}
}

// win32PlanComposition computes the atomic Handler delivery for one
// WM_IME_COMPOSITION message, combining simultaneous GCS_RESULTSTR and
// GCS_COMPSTR payloads into a single IMECommitEvent with HasNextPreedit.
func win32PlanComposition(hasResult bool, resultText string, hasComp bool, compText string, compCaret int, hadPreedit bool) win32IMEPlan {
	if hasResult {
		if resultText != "" {
			ev := platform.IMECommitEvent{Text: resultText}
			nextText, nextCaret := "", 0
			if hasComp && compText != "" {
				ev.HasNextPreedit = true
				ev.NextPreedit = win32PreeditEvent(compText, compCaret)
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
				preedit:     win32PreeditEvent(compText, compCaret),
				nextPreedit: compText,
				nextCaret:   compCaret,
			}
		}
		if hadPreedit {
			return win32IMEPlan{action: win32IMEPreedit}
		}
		return win32IMEPlan{action: win32IMENoop}
	}
	if hasComp {
		return win32IMEPlan{
			action:      win32IMEPreedit,
			preedit:     win32PreeditEvent(compText, compCaret),
			nextPreedit: compText,
			nextCaret:   compCaret,
		}
	}
	return win32IMEPlan{action: win32IMEPreedit}
}

// win32SessionShouldReset reports whether SetTextInput(ti) changes the active
// IME session, toggles Secure mode, or increments CompositionResetSeq.
func win32SessionShouldReset(
	curField bool,
	curSession platform.TextInputSession,
	curSecure bool,
	curResetSeq uint32,
	ti *platform.TextInput,
) bool {
	field := ti != nil
	session := platform.TextInputSessionOf(ti)
	secure := field && ti.Secure
	var resetSeq uint32
	if field {
		resetSeq = ti.CompositionResetSeq
	}
	return field != curField || session != curSession || secure != curSecure || (field && resetSeq != curResetSeq)
}
