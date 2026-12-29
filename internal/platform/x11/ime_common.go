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

// x11ShouldResetIM reports whether SetTextInput(ti) requires resetting XIC via
// XmbResetIC: field session switch, Secure mode change, or an explicit
// CompositionResetSeq increment within the same session. Pure selection or
// committed text updates leave the session intact and never trigger a blocking
// XmbResetIC.
func x11ShouldResetIM(curSession platform.TextInputSession, curSecure bool, curResetSeq uint32, ti *platform.TextInput) bool {
	nextSession := platform.TextInputSessionOf(ti)
	nextSecure := ti != nil && ti.Secure
	if nextSession != curSession || nextSecure != curSecure {
		return true
	}
	return ti != nil && ti.CompositionResetSeq != curResetSeq
}
