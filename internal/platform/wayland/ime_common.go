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
// a structured PreeditEvent. Negative cursor_begin or cursor_end hides the
// caret (HasSelection == false); otherwise [cursorBegin, cursorEnd] is clamped
// and normalized to an ordered UTF-8 byte interval.
func waylandPreeditEvent(text string, cursorBegin, cursorEnd int32) platform.PreeditEvent {
	if text == "" {
		return platform.PreeditEvent{}
	}
	if cursorBegin < 0 || cursorEnd < 0 {
		return platform.PreeditEvent{Text: text}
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
		Text:         text,
		SelStart:     start,
		SelEnd:       end,
		HasSelection: true,
	}
}

// waylandIMECommitEvent packs a zwp_text_input_v3::done batch that carries a
// commit_string or delete_surrounding_text into one atomic IMECommitEvent.
// When neither is present it returns (zero, false) so the caller delivers a
// pure PreeditEvent update instead.
func waylandIMECommitEvent(batch textInputBatch, surroundValid bool) (platform.IMECommitEvent, bool) {
	hasDelete := (batch.before != 0 || batch.after != 0) && surroundValid
	hasCommit := batch.commit != ""
	if !hasDelete && !hasCommit {
		return platform.IMECommitEvent{}, false
	}
	ev := platform.IMECommitEvent{Text: batch.commit}
	if hasDelete {
		ev.DeleteBefore = int(min(batch.before, math.MaxInt32))
		ev.DeleteAfter = int(min(batch.after, math.MaxInt32))
	}
	if batch.preedit != "" {
		ev.HasNextPreedit = true
		ev.NextPreedit = waylandPreeditEvent(batch.preedit, batch.cursorBegin, batch.cursorEnd)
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
	waylandSyncResetSameSession
)

// waylandSyncAction determines whether SetTextInput(value) should disable
// text-input, switch sessions, silently reset the current session for an
// explicit CompositionResetSeq bump, or perform an in-place update.
func waylandSyncAction(curSession platform.TextInputSession, curResetSeq uint32, value *platform.TextInput) waylandSyncMode {
	want := platform.TextInputSessionOf(value)
	if value == nil || value.Secure || !want.Active() {
		return waylandSyncDisable
	}
	if !curSession.Active() {
		return waylandSyncUpdate
	}
	if curSession != want {
		return waylandSyncSwitchSession
	}
	if value.CompositionResetSeq != curResetSeq {
		return waylandSyncResetSameSession
	}
	return waylandSyncUpdate
}

// waylandPreeditFallback selects the committed surrounding fallback for a
// pure-preedit zwp_text_input_v3::done event. While w.textInputSeq still
// matches commitSeq recorded at the last commit or sync, pending (from a
// commit deferred under waitForDone) takes precedence over sent so deferred
// committed text is neither lost nor rolled back by stale curTI.Text. Once a
// newer SetTextInput arrives (curSeq != commitSeq), returning an invalid
// fallback lets waylandCommittedSurrounding read the newer TextInput.Text.
func waylandPreeditFallback(
	curSeq, commitSeq uint64,
	pending, sent surroundingText,
) surroundingText {
	if curSeq != commitSeq {
		return surroundingText{}
	}
	if pending.valid {
		return pending
	}
	return sent
}

// waylandDoneChangeCause chooses zwp_text_input_v3::change_cause when flushing
// surrounding_text at the end of applyTextInput. For a commit batch or a
// pure-preedit batch still on the same TextInput revision (curSeq ==
// commitSeq), pendingCause is preserved so a stale TextChangeExternal carried
// on an earlier TextInput cannot overwrite a deferred imeChangeInputMethod.
// Only when a newer TextInput revision arrived (curSeq != commitSeq) does
// value.ChangeCause take effect (defaulting to imeChangeOther).
func waylandDoneChangeCause(
	isCommit bool,
	curSeq, commitSeq uint64,
	value *platform.TextInput,
	pendingCause uint32,
) uint32 {
	if isCommit || curSeq == commitSeq {
		return pendingCause
	}
	return waylandChangeCause(value, imeChangeOther)
}

// waylandCommittedSurrounding derives the committed surrounding text to report
// to the compositor from Handler.TextState and the latest TextInput metadata.
// Immediately after an atomic IMECommit that also started a follow-up preedit
// (afterCommit == true && doc.MarkStart >= 0), the marked range is stripped
// from doc.Text so surrounding reflects the newly committed text before the
// next SetTextInput frame arrives. Subsequent pure preedit updates in the same
// frame preserve fallback when valid so stale value.Text never rolls back the
// compositor's surrounding text.
func waylandCommittedSurrounding(
	doc platform.TextState,
	value *platform.TextInput,
	fallback surroundingText,
	afterCommit bool,
	selectionFn func() (cursor, anchor int),
) surroundingText {
	if doc.MarkStart < 0 {
		cursor, anchor := doc.SelEnd, doc.SelStart
		if selectionFn != nil {
			cursor, anchor = selectionFn()
		}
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
