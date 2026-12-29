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

type win32SessionResetKind uint8

const (
	win32SessionKeep win32SessionResetKind = iota
	win32SessionChanged
	win32SessionResetSame
)

// win32SessionResetKindFor classifies how SetTextInput(ti) affects the active
// IME session: cross-session/secure transition (drop with Preedit clear),
// same-session CompositionResetSeq bump (silent drop without Preedit echo),
// or keep.
func win32SessionResetKindFor(
	curField bool,
	curSession platform.TextInputSession,
	curSecure bool,
	curResetSeq uint32,
	ti *platform.TextInput,
) win32SessionResetKind {
	field := ti != nil
	session := platform.TextInputSessionOf(ti)
	secure := field && ti.Secure
	if field != curField || session != curSession || secure != curSecure {
		return win32SessionChanged
	}
	if field && ti.CompositionResetSeq != curResetSeq {
		return win32SessionResetSame
	}
	return win32SessionKeep
}
