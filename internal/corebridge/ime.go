package corebridge

// IMEClauseStyle encoding values for IMEClauseDTO.Style.
const (
	IMEClauseRaw       uint8 = 0
	IMEClauseConverted uint8 = 1
	IMEClauseSelected  uint8 = 2
)

// IMEClauseDTO describes one styled preedit clause in UTF-8 byte offsets
// relative to IMEStateDTO.Preedit.
type IMEClauseDTO struct {
	Start int
	End   int
	Style uint8
}

// IMEStateDTO is a pure-value snapshot of the focused editable field's IME
// state. Secure fields report Redacted=true with empty DocumentText/Preedit,
// nil Clauses, and MarkStart=MarkEnd=-1.
type IMEStateDTO struct {
	Active            bool
	Redacted          bool
	FieldID           string
	DocumentText      string
	Preedit           string
	SelectionStart    int
	SelectionEnd      int
	MarkStart         int
	MarkEnd           int
	SelectionReversed bool
	Clauses           []IMEClauseDTO
}

// IMETextInputDTO is a pure-value copy of platform.TextInput emitted by
// SetTextInput for headless IME synchronization tests.
type IMETextInputDTO struct {
	ID         string
	X, Y, W, H float32
	Text       string
	CaretX     float32
	CaretY     float32
	CaretH     float32
	Multiline  bool
	Secure     bool
	SelStart   int
	SelEnd     int
	Selecting  bool
	AppChanges uint32
}

// IMERectDTO is a pure-value logical rectangle in window coordinates.
type IMERectDTO struct {
	X, Y, Width, Height float32
}

// HeadlessIMEBridge exposes headless IME input injection, capture hooks, and
// read-only geometry/state queries across corebridge.
type HeadlessIMEBridge interface {
	SendPreedit(text string, caret int)
	SendPreeditWithClauses(text string, selStart, selEnd int, clauses []IMEClauseDTO)
	ReplaceText(start, end int, text string)
	SelectText(start, end int)
	SetCommitCompositionOnBlur(commit bool)
	SetIMECaptureHook(onSet func(ti *IMETextInputDTO), onCommit func())
	IMEState() (IMEStateDTO, bool)
	QueryTextInputFocused(id string) bool
	QueryTextRect(start, end int) (box IMERectDTO, ok bool)
	QueryTextRectRange(start, end int) (box IMERectDTO, first, last int, ok bool)
	QueryTextIndexAt(x, y float32) int
	IMEAnchorRect() (box IMERectDTO, ok bool)
}
