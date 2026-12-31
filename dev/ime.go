package dev

import (
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/corebridge"
)

// IMEClauseStyle classifies a preedit clause for underline and highlight styling.
type IMEClauseStyle uint8

const (
	// IMEClauseRaw marks unsegmented or unconfirmed input.
	IMEClauseRaw IMEClauseStyle = iota
	// IMEClauseConverted marks a converted clause that is not currently selected.
	IMEClauseConverted
	// IMEClauseSelected marks the actively targeted clause in a composition.
	IMEClauseSelected
)

// IMEChangeCause classifies why the focused field's committed document or
// selection changed before the latest SetTextInput synchronization.
type IMEChangeCause uint8

const (
	// IMEChangeNone reports geometry, focus, or state sync without a document or selection edit.
	IMEChangeNone IMEChangeCause = iota
	// IMEChangeIME reports a document or selection update originated by an IME event.
	IMEChangeIME
	// IMEChangeExternal reports a document or selection update originated outside the IME.
	IMEChangeExternal
)

// IMEClause describes one styled segment of an active IME preedit string in
// UTF-8 byte offsets relative to IMEState.Preedit.
type IMEClause struct {
	Start int
	End   int
	Style IMEClauseStyle
}

// IMEPreedit describes a session-scoped preedit payload carried by an atomic
// IMECommit follow-up preedit.
type IMEPreedit struct {
	Session        uint64
	Text           string
	SelectionStart int
	SelectionEnd   int
	HasSelection   bool
	Clauses        []IMEClause
}

// IMECommit describes one atomic session-scoped IME commit event.
type IMECommit struct {
	Session         uint64
	FromComposition bool
	DeleteBefore    int
	DeleteAfter     int
	HasReplaceRange bool
	ReplaceStart    int
	ReplaceEnd      int
	Text            string
	HasNextPreedit  bool
	NextPreedit     IMEPreedit
}

// IMEState snapshots the focused editable field as seen by an input method.
// Secure fields set Redacted=true with empty DocumentText and Preedit, nil
// Clauses, and MarkStart=MarkEnd=-1.
type IMEState struct {
	Active            bool
	Redacted          bool
	Session           uint64
	FieldID           string
	DocumentText      string
	Preedit           string
	SelectionStart    int
	SelectionEnd      int
	MarkStart         int
	MarkEnd           int
	SelectionReversed bool
	Clauses           []IMEClause
}

// IMETextInput captures one SetTextInput payload emitted to the host platform.
type IMETextInput struct {
	ID             string
	Bounds         core.Rect
	Text           string
	CaretX         float32
	CaretY         float32
	CaretHeight    float32
	Multiline      bool
	Secure         bool
	SelectionStart int
	SelectionEnd   int
	Selecting      bool
	Session        uint64
	TextRev        uint64
	ChangeCause    IMEChangeCause
}

func encodeIMEClausesToBridge(clauses []IMEClause) []corebridge.IMEClauseDTO {
	if len(clauses) == 0 {
		return nil
	}
	dto := make([]corebridge.IMEClauseDTO, len(clauses))
	for i, cl := range clauses {
		dto[i] = corebridge.IMEClauseDTO{
			Start: cl.Start,
			End:   cl.End,
			Style: uint8(cl.Style),
		}
	}
	return dto
}

// SendPreedit injects an IME preedit update bound to the current active IME
// session with a collapsed caret offset. Empty text ends the active composition.
// Nil and closed handles are safe no-ops.
func (h *Headless) SendPreedit(text string, caret int) {
	if h.isNil() {
		return
	}
	h.handle.SendPreedit(text, caret)
}

// SendPreeditWithClauses injects an IME preedit update bound to the current
// active IME session with selection offsets and styled clauses. Empty text ends
// the active composition.
func (h *Headless) SendPreeditWithClauses(text string, selectionStart, selectionEnd int, clauses []IMEClause) {
	if h.isNil() {
		return
	}
	h.handle.SendPreeditWithClauses(text, selectionStart, selectionEnd, encodeIMEClausesToBridge(clauses))
}

// SendIMECommit injects one atomic session-scoped IME commit event. Nil and
// closed handles are safe no-ops.
func (h *Headless) SendIMECommit(ev IMECommit) {
	if h.isNil() {
		return
	}
	dto := corebridge.IMECommitDTO{
		Session:         ev.Session,
		FromComposition: ev.FromComposition,
		DeleteBefore:    ev.DeleteBefore,
		DeleteAfter:     ev.DeleteAfter,
		HasReplaceRange: ev.HasReplaceRange,
		ReplaceStart:    ev.ReplaceStart,
		ReplaceEnd:      ev.ReplaceEnd,
		Text:            ev.Text,
		HasNextPreedit:  ev.HasNextPreedit,
	}
	if ev.HasNextPreedit {
		dto.NextPreedit = corebridge.IMEPreeditDTO{
			Session:      ev.NextPreedit.Session,
			Text:         ev.NextPreedit.Text,
			SelStart:     ev.NextPreedit.SelectionStart,
			SelEnd:       ev.NextPreedit.SelectionEnd,
			HasSelection: ev.NextPreedit.HasSelection,
			Clauses:      encodeIMEClausesToBridge(ev.NextPreedit.Clauses),
		}
	}
	h.handle.SendIMECommit(dto)
}

// ReplaceText replaces UTF-8 byte range [start, end) in the focused editable
// field as an input-method rewrite when no composition is active.
func (h *Headless) ReplaceText(start, end int, text string) {
	if h.isNil() {
		return
	}
	h.handle.ReplaceText(start, end, text)
}

// SelectText sets the selection of the focused editable field to [start, end)
// when no composition is active.
func (h *Headless) SelectText(start, end int) {
	if h.isNil() {
		return
	}
	h.handle.SelectText(start, end)
}

// SetCommitCompositionOnBlur overrides the simulated platform's blur-commit
// policy for this headless window (default true).
func (h *Headless) SetCommitCompositionOnBlur(commit bool) {
	if h.isNil() {
		return
	}
	h.handle.SetCommitCompositionOnBlur(commit)
}

// SetIMECaptureHook registers headless platform callbacks observing outbound
// SetTextInput updates and optional CompositionController.CommitComposition(session)
// exit notifications. An observer with a nil onCommit leaves the default
// blur-commit policy unchanged; only SetCommitCompositionOnBlur overrides it.
// Passing both nil removes any installed hook.
func (h *Headless) SetIMECaptureHook(onSet func(input *IMETextInput), onCommit func(session uint64)) {
	if h.isNil() {
		return
	}
	if onSet == nil && onCommit == nil {
		h.handle.SetIMECaptureHook(nil, nil)
		return
	}
	var bridgeSet func(*corebridge.IMETextInputDTO)
	if onSet != nil {
		bridgeSet = func(ti *corebridge.IMETextInputDTO) {
			if ti == nil {
				onSet(nil)
				return
			}
			cp := IMETextInput{
				ID:             ti.ID,
				Bounds:         core.Rect{X: ti.X, Y: ti.Y, Width: ti.W, Height: ti.H},
				Text:           ti.Text,
				CaretX:         ti.CaretX,
				CaretY:         ti.CaretY,
				CaretHeight:    ti.CaretH,
				Multiline:      ti.Multiline,
				Secure:         ti.Secure,
				SelectionStart: ti.SelStart,
				SelectionEnd:   ti.SelEnd,
				Selecting:      ti.Selecting,
				Session:        ti.Session,
				TextRev:        ti.TextRev,
				ChangeCause:    IMEChangeCause(ti.ChangeCause),
			}
			onSet(&cp)
		}
	}
	h.handle.SetIMECaptureHook(bridgeSet, onCommit)
}

// IMEState returns the current IME snapshot of the focused editable field.
// When no editable field is focused or the handle is closed, ok is false and
// MarkStart/MarkEnd are -1.
func (h *Headless) IMEState() (IMEState, bool) {
	empty := IMEState{MarkStart: -1, MarkEnd: -1}
	if h.isNil() {
		return empty, false
	}
	dto, ok := h.handle.IMEState()
	if !ok {
		return empty, false
	}
	var clauses []IMEClause
	if len(dto.Clauses) > 0 {
		clauses = make([]IMEClause, len(dto.Clauses))
		for i, cl := range dto.Clauses {
			clauses[i] = IMEClause{
				Start: cl.Start,
				End:   cl.End,
				Style: IMEClauseStyle(cl.Style),
			}
		}
	}
	return IMEState{
		Active:            dto.Active,
		Redacted:          dto.Redacted,
		Session:           dto.Session,
		FieldID:           dto.FieldID,
		DocumentText:      dto.DocumentText,
		Preedit:           dto.Preedit,
		SelectionStart:    dto.SelectionStart,
		SelectionEnd:      dto.SelectionEnd,
		MarkStart:         dto.MarkStart,
		MarkEnd:           dto.MarkEnd,
		SelectionReversed: dto.SelectionReversed,
		Clauses:           clauses,
	}, true
}

// QueryTextInputFocused reports whether id matches the live focused editable
// field ID (AX-aligned).
func (h *Headless) QueryTextInputFocused(id string) bool {
	if h.isNil() {
		return false
	}
	return h.handle.QueryTextInputFocused(id)
}

// QueryTextRect returns the logical window-coordinate rectangle of UTF-8 byte
// range [start, end) in the focused editable field's IME document.
func (h *Headless) QueryTextRect(start, end int) (core.Rect, bool) {
	if h.isNil() {
		return core.Rect{}, false
	}
	box, ok := h.handle.QueryTextRect(start, end)
	if !ok {
		return core.Rect{}, false
	}
	return core.Rect{X: box.X, Y: box.Y, Width: box.Width, Height: box.Height}, true
}

// QueryTextRectRange returns the first visually contiguous rectangle and its
// covered UTF-8 byte range [first, last) within [start, end).
func (h *Headless) QueryTextRectRange(start, end int) (box core.Rect, first, last int, ok bool) {
	if h.isNil() {
		return core.Rect{}, 0, 0, false
	}
	b, f, l, valid := h.handle.QueryTextRectRange(start, end)
	if !valid {
		return core.Rect{}, 0, 0, false
	}
	return core.Rect{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}, f, l, true
}

// QueryTextIndexAt returns the UTF-8 byte offset nearest to logical window
// point (x, y) in the focused editable field's IME document, or -1 if outside
// or unavailable.
func (h *Headless) QueryTextIndexAt(x, y float32) int {
	if h.isNil() {
		return -1
	}
	return h.handle.QueryTextIndexAt(x, y)
}

// IMEAnchorRect returns the logical window-coordinate anchor rectangle for
// positioning an IME candidate window (field content box for secure fields).
func (h *Headless) IMEAnchorRect() (core.Rect, bool) {
	if h.isNil() {
		return core.Rect{}, false
	}
	box, ok := h.handle.IMEAnchorRect()
	if !ok {
		return core.Rect{}, false
	}
	return core.Rect{X: box.X, Y: box.Y, Width: box.Width, Height: box.Height}, true
}
