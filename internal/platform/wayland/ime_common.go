package wayland

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	imeChangeInputMethod = 0
	imeChangeOther       = 1
	maxSurroundingBytes  = 4000
)

type surroundingText struct {
	text           string
	cursor, anchor int
	valid          bool
}

type textInputBatch struct {
	preedit, commit        string
	cursorBegin, cursorEnd int32
	before, after          uint32
}

// waylandPreeditEvent converts zwp_text_input_v3::preedit_string arguments into
// a structured PreeditEvent for a non-zero session (D4676). Negative
// cursor_begin or cursor_end hides the caret (HasSelection == false);
// otherwise [cursorBegin, cursorEnd] is clamped and normalized to an ordered
// UTF-8 byte interval.
func waylandPreeditEvent(session uint64, text string, cursorBegin, cursorEnd int32) platform.PreeditEvent {
	if text == "" {
		return platform.PreeditEvent{Session: session}
	}
	if cursorBegin < 0 || cursorEnd < 0 {
		return platform.PreeditEvent{Session: session, Text: text}
	}
	rawStart, rawEnd := int(cursorBegin), int(cursorEnd)
	if rawStart > rawEnd {
		rawStart, rawEnd = rawEnd, rawStart
	}
	start := textRuneFloor(text, rawStart)
	end := start
	if rawEnd > rawStart {
		end = textRuneCeil(text, rawEnd)
	}
	return platform.PreeditEvent{
		Session:      session,
		Text:         text,
		SelStart:     start,
		SelEnd:       end,
		HasSelection: true,
	}
}

// waylandIMECommitEvent packs a zwp_text_input_v3::done batch that carries a
// commit_string or delete_surrounding_text into one atomic IMECommitEvent for
// a non-zero session (D4676). When neither is present it returns (zero, false)
// so the caller delivers a pure PreeditEvent update instead.
func waylandIMECommitEvent(session uint64, batch textInputBatch, surroundValid bool) (platform.IMECommitEvent, bool) {
	hasDelete := (batch.before != 0 || batch.after != 0) && surroundValid
	hasCommit := batch.commit != ""
	if session == 0 || (!hasDelete && !hasCommit) {
		return platform.IMECommitEvent{}, false
	}
	ev := platform.IMECommitEvent{
		Session:         session,
		FromComposition: true,
		Text:            batch.commit,
	}
	if hasDelete {
		ev.DeleteBefore = int(min(batch.before, math.MaxInt32))
		ev.DeleteAfter = int(min(batch.after, math.MaxInt32))
	}
	if batch.preedit != "" {
		ev.HasNextPreedit = true
		ev.NextPreedit = waylandPreeditEvent(session, batch.preedit, batch.cursorBegin, batch.cursorEnd)
	}
	return ev, true
}

// waylandChangeCause maps platform.TextInput.ChangeCause to
// zwp_text_input_v3::change_cause, falling back to fallback when unset.
func waylandChangeCause(value *platform.TextInput, fallback uint32) uint32 {
	if value != nil {
		switch value.ChangeCause {
		case platform.TextChangeNone:
			return fallback
		case platform.TextChangeIME:
			return imeChangeInputMethod
		case platform.TextChangeExternal:
			return imeChangeOther
		}
	}
	return fallback
}

type waylandSyncMode uint8

const (
	waylandSyncUpdate waylandSyncMode = iota
	waylandSyncDisable
	waylandSyncSwitchSession
)

// waylandTextInputSemanticEqual reports whether two TextInput snapshots are
// identical across all IME-relevant fields, ignoring accessibility ID only.
func waylandTextInputSemanticEqual(a, b platform.TextInput) bool {
	a.ID = ""
	b.ID = ""
	return a == b
}

// waylandSyncAction determines whether SetTextInput(value) should disable
// text-input, switch sessions, or perform an in-place update (D4676).
// Session == 0 never falls back to ID.
func waylandSyncAction(curSession uint64, value *platform.TextInput) waylandSyncMode {
	want := platform.ActiveIMESession(value)
	if want == 0 {
		return waylandSyncDisable
	}
	if curSession == 0 {
		return waylandSyncUpdate
	}
	if curSession != want {
		return waylandSyncSwitchSession
	}
	return waylandSyncUpdate
}

// waylandPreeditFallback selects the committed surrounding fallback for a
// pure-preedit zwp_text_input_v3::done event. While the window revision still
// matches commitRev recorded at the last commit or sync, pending (from a
// commit deferred under waitForDone) takes precedence over sent so deferred
// committed text is neither lost nor rolled back by stale TextInput.Text. Once
// a newer SetTextInput arrives (curRev != commitRev), returning an invalid
// fallback lets waylandCommittedSurrounding read the newer TextInput.Text.
func waylandPreeditFallback(
	curRev, commitRev uint64,
	pending, sent surroundingText,
) surroundingText {
	if curRev != commitRev {
		return surroundingText{}
	}
	if pending.valid {
		return pending
	}
	return sent
}

// waylandDoneChangeCause chooses zwp_text_input_v3::change_cause when flushing
// surrounding_text at the end of applyTextInput. For a commit batch or a
// pure-preedit batch still on the same revision (curRev == commitRev),
// pendingCause is preserved so a stale TextChangeExternal carried on an
// earlier TextInput cannot overwrite a deferred imeChangeInputMethod. Only
// when a newer TextInput revision arrived (curRev != commitRev) does
// value.ChangeCause take effect (defaulting to imeChangeOther).
func waylandDoneChangeCause(
	isCommit bool,
	curRev, commitRev uint64,
	value *platform.TextInput,
	pendingCause uint32,
) uint32 {
	if isCommit || curRev == commitRev {
		return pendingCause
	}
	return waylandChangeCause(value, imeChangeOther)
}

// waylandSelectionOffsets returns the directed (cursor, anchor) UTF-8 byte
// offsets for doc using TextState.SelectionReversed (D4676, applies to all
// selections, removing the sessionless TextLines(id) dependency).
func waylandSelectionOffsets(doc platform.TextState) (cursor, anchor int) {
	if doc.SelectionReversed {
		return doc.SelStart, doc.SelEnd
	}
	return doc.SelEnd, doc.SelStart
}

// waylandCommittedSurrounding derives the committed surrounding text to report
// to the compositor from TextInputSessionReader.TextStateFor and the latest
// TextInput value copy.
func waylandCommittedSurrounding(
	doc platform.TextState,
	value *platform.TextInput,
	fallback surroundingText,
	afterCommit bool,
) surroundingText {
	if doc.MarkStart < 0 {
		cursor, anchor := waylandSelectionOffsets(doc)
		return trimSurrounding(doc.Text, cursor, anchor)
	}
	if afterCommit && doc.MarkStart <= doc.MarkEnd && doc.MarkEnd <= len(doc.Text) {
		committed := doc.Text[:doc.MarkStart] + doc.Text[doc.MarkEnd:]
		return trimSurrounding(committed, doc.MarkStart, doc.MarkStart)
	}
	if fallback.valid {
		return fallback
	}
	if value != nil {
		cursor, anchor := value.SelEnd, value.SelStart
		if doc.SelectionReversed {
			cursor, anchor = anchor, cursor
		}
		return trimSurrounding(value.Text, cursor, anchor)
	}
	return surroundingText{}
}

func trimSurrounding(text string, cursor, anchor int) surroundingText {
	cursor, anchor = textRuneFloor(text, cursor), textRuneFloor(text, anchor)
	first, last := min(cursor, anchor), max(cursor, anchor)
	if last-first > maxSurroundingBytes {
		return surroundingText{}
	}
	start, end := 0, len(text)
	if end > maxSurroundingBytes {
		start = max(0, min(first-(maxSurroundingBytes-(last-first))/2, end-maxSurroundingBytes))
		start = min(first, textRuneCeil(text, start))
		end = textRuneFloor(text, min(end, start+maxSurroundingBytes))
	}
	part := text[start:end]
	if !utf8.ValidString(part) || strings.IndexByte(part, 0) >= 0 {
		return surroundingText{}
	}
	if len(part) != len(text) {
		part = strings.Clone(part)
	}
	return surroundingText{part, cursor - start, anchor - start, true}
}

func textRuneFloor(text string, offset int) int {
	offset = min(max(offset, 0), len(text))
	for offset > 0 && offset < len(text) && !utf8.RuneStart(text[offset]) {
		offset--
	}
	return offset
}

func textRuneCeil(text string, offset int) int {
	offset = min(max(offset, 0), len(text))
	for offset < len(text) && !utf8.RuneStart(text[offset]) {
		offset++
	}
	return offset
}
