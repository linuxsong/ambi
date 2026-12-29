package x11

import "github.com/linuxsong/ambi/internal/platform"

// x11PreeditEvent wraps an XIM on-the-spot composition string and UTF-8 byte
// caret into a structured PreeditEvent for a non-zero session (D4676).
func x11PreeditEvent(session uint64, s string, caret int) platform.PreeditEvent {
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

// x11IMECommitEvent builds an atomic IMECommitEvent for an XIM commit string.
func x11IMECommitEvent(session uint64, text string) platform.IMECommitEvent {
	return platform.IMECommitEvent{
		Session:         session,
		FromComposition: true,
		Text:            text,
	}
}

type x11IMResetKind uint8

const (
	x11IMResetNone x11IMResetKind = iota
	x11IMResetSessionChanged
)

// x11IMResetKindFor classifies whether SetTextInput(ti) changes the active
// non-zero IME session or Secure state and thus requires resetting XIC via
// XmbResetIC (D4676). Pure selection, text, or accessibility ID updates within
// the same Session leave XIC intact; Session == 0 never falls back to ID.
func x11IMResetKindFor(curSession uint64, curSecure bool, ti *platform.TextInput) x11IMResetKind {
	nextSession := platform.ActiveIMESession(ti)
	nextSecure := ti != nil && ti.Secure
	if nextSession != curSession || nextSecure != curSecure {
		return x11IMResetSessionChanged
	}
	return x11IMResetNone
}
