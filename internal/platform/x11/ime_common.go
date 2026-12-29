package x11

import "github.com/linuxsong/ambi/internal/platform"

// x11PreeditEvent wraps an XIM on-the-spot composition string and UTF-8 byte
// caret into a structured PreeditEvent (D4672).
func x11PreeditEvent(s string, caret int) platform.PreeditEvent {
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

// x11IMECommitEvent builds an atomic IMECommitEvent for an XIM commit string.
func x11IMECommitEvent(text string) platform.IMECommitEvent {
	return platform.IMECommitEvent{Text: text}
}

type x11IMResetKind uint8

const (
	x11IMResetNone x11IMResetKind = iota
	x11IMResetSessionChanged
	x11IMResetSameSession
)

// x11IMResetKindFor classifies whether SetTextInput(ti) requires resetting XIC
// via XmbResetIC: session/Secure transition (clears preedit via Handler),
// same-session CompositionResetSeq increment (silently clears local preedit
// without echoing Preedit("") back to Handler), or none. Pure selection or
// committed text updates leave the session intact and never trigger a blocking
// XmbResetIC.
func x11IMResetKindFor(curSession platform.TextInputSession, curSecure bool, curResetSeq uint32, ti *platform.TextInput) x11IMResetKind {
	nextSession := platform.TextInputSessionOf(ti)
	nextSecure := ti != nil && ti.Secure
	if nextSession != curSession || nextSecure != curSecure {
		return x11IMResetSessionChanged
	}
	if ti != nil && ti.CompositionResetSeq != curResetSeq {
		return x11IMResetSameSession
	}
	return x11IMResetNone
}
