package core

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/text"
)

const (
	undoMaxBytes            = 64 << 10
	undoMaxSteps            = 200
	editInlineCap           = 16
	editDiffRingCap         = 8
	singleLineBreakSentinel = '\x1f'
)

var (
	// These sentinel errors intentionally do NOT wrap ErrInvalidInput so they
	// are both recorded in Errors() and dispatched to App.OnError.
	errInvalidTextOffset = errors.New("core: invalid text offset")
	errInvalidTextRange  = errors.New("core: invalid text range")
	errInvalidUTF8Text   = errors.New("core: invalid UTF-8 text")
	errNilTextFieldState = errors.New("core: EditableText requires a non-nil *TextFieldState")
	errDupTextFieldState = errors.New("core: TextFieldState bound to multiple EditableText nodes in active trees")
)

// TextRange represents a half-open UTF-8 byte interval [Start, End) with Start <= End.
type TextRange struct {
	Start int
	End   int
}

// Empty reports whether r covers zero bytes.
func (r TextRange) Empty() bool { return r.Start >= r.End }

// Len returns the non-negative byte length of r.
func (r TextRange) Len() int { return max(0, r.End-r.Start) }

// TextSelection is a directed selection in UTF-8 byte offsets.
type TextSelection struct {
	Anchor int
	Focus  int
}

// CollapsedSelection returns a caret selection positioned at offset.
func CollapsedSelection(offset int) TextSelection {
	return TextSelection{Anchor: offset, Focus: offset}
}

// Range returns the normalized half-open range spanning Anchor and Focus.
func (s TextSelection) Range() TextRange {
	if s.Anchor <= s.Focus {
		return TextRange{Start: s.Anchor, End: s.Focus}
	}
	return TextRange{Start: s.Focus, End: s.Anchor}
}

// Collapsed reports whether Anchor equals Focus.
func (s TextSelection) Collapsed() bool { return s.Anchor == s.Focus }

// TextEditChange describes a candidate edit presented to an InputFilter.
type TextEditChange struct {
	OldText      string
	OldSelection TextSelection
	Range        TextRange
	Inserted     string
	NewText      string
	NewSelection TextSelection
}

// InputFilter inspects and optionally rewrites or rejects a candidate edit.
type InputFilter func(change TextEditChange) (newText string, newSelection TextSelection, accept bool)

// TextEditBuffer stages atomic text and selection edits inside TextFieldState.Edit.
type TextEditBuffer struct {
	state  *TextFieldState
	text   string
	sel    TextSelection
	err    error
	closed bool
}

func (b *TextEditBuffer) checkOpen(op string) {
	if b == nil || b.closed {
		panic(lifecyclePhaseError{op: op, phase: "closed edit buffer"})
	}
}

// Text returns the staged buffer text.
func (b *TextEditBuffer) Text() string {
	b.checkOpen("TextEditBuffer.Text")
	return b.text
}

// Selection returns the staged buffer selection.
func (b *TextEditBuffer) Selection() TextSelection {
	b.checkOpen("TextEditBuffer.Selection")
	return b.sel
}

// Replace replaces r with replacement in the staged buffer. Invalid offsets,
// ranges, or UTF-8 latch the first error and short-circuit subsequent edits.
func (b *TextEditBuffer) Replace(r TextRange, replacement string) {
	b.checkOpen("TextEditBuffer.Replace")
	if b.err != nil {
		return
	}
	if err := validateTextRange(b.text, r); err != nil {
		b.err = err
		return
	}
	if !utf8.ValidString(replacement) {
		b.err = errInvalidUTF8Text
		return
	}
	next := b.text[:r.Start] + replacement + b.text[r.End:]
	caret := snapToGraphemeBoundary(next, r.Start+len(replacement))
	b.text = next
	b.sel = CollapsedSelection(caret)
}

// Select updates the staged buffer selection. Invalid offsets latch the first
// error and short-circuit subsequent edits.
func (b *TextEditBuffer) Select(sel TextSelection) {
	b.checkOpen("TextEditBuffer.Select")
	if b.err != nil {
		return
	}
	if err := validateTextOffset(b.text, sel.Anchor); err != nil {
		b.err = err
		return
	}
	if err := validateTextOffset(b.text, sel.Focus); err != nil {
		b.err = err
		return
	}
	b.sel = snapSelectionToGraphemes(b.text, sel)
}

type editMergeKind uint8

const (
	editMergeNone editMergeKind = iota
	editMergeInsert
	editMergeBackspace
	editMergeDelete
)

// editBytes stores up to editInlineCap bytes inline and clones larger payloads
// so undo history never pins a huge document backing string.
type editBytes struct {
	inline [editInlineCap]byte
	n      uint8
	heap   string
}

func makeEditBytes(s string) editBytes {
	if len(s) <= editInlineCap {
		var eb editBytes
		eb.n = uint8(len(s))
		copy(eb.inline[:], s)
		return eb
	}
	return editBytes{heap: strings.Clone(s)}
}

func (e editBytes) Len() int {
	if e.heap != "" {
		return len(e.heap)
	}
	return int(e.n)
}

func (e editBytes) String() string {
	if e.heap != "" {
		return e.heap
	}
	return string(e.inline[:e.n])
}

type undoEntry struct {
	start    int
	oldBytes editBytes
	newBytes editBytes
	oldSel   TextSelection
	newSel   TextSelection
	oldAff   text.Affinity
	newAff   text.Affinity
	cost     int
}

type editDiffEntry struct {
	start  int
	oldEnd int
	newEnd int
}

type textFieldDepNode struct {
	src  sourceCore
	host *TextFieldState
}

func (d *textFieldDepNode) depOwner() *App {
	if d.host != nil {
		return d.host.ownerApp
	}
	return d.src.ownerApp
}

func (d *textFieldDepNode) depValidateOwner(app *App, op string, _ map[depNode]struct{}) {
	checkOwnerMatch(d.depOwner(), app, op)
}

func (d *textFieldDepNode) depCollectApp(found **App, op string, _ *map[depNode]struct{}) {
	owner := d.depOwner()
	if owner == nil {
		return
	}
	if *found != nil && *found != owner {
		panic(lifecyclePhaseError{op: op, phase: "cross-app access"})
	}
	*found = owner
}

func (d *textFieldDepNode) depBind(app *App, op string) {
	if d.host != nil {
		d.host.bindApp(app, op)
		return
	}
	d.src.depBind(app, op)
}

func (d *textFieldDepNode) depAssignOwner(app *App, _ map[depNode]struct{}) {
	if d.host != nil {
		if d.host.ownerApp == nil {
			d.host.ownerApp = app
			d.host.textDep.src.ownerApp = app
			d.host.selDep.src.ownerApp = app
			d.host.historyDep.src.ownerApp = app
		}
		return
	}
	if d.src.ownerApp == nil {
		d.src.ownerApp = app
	}
}

func (d *textFieldDepNode) depVersion() uint64 { return d.src.version }

func (d *textFieldDepNode) depIsStale() bool { return false }

func (d *textFieldDepNode) depPull(*notifyPass, string, *App, *computedContext) {}

func (d *textFieldDepNode) depHasDrift(*map[depNode]struct{}, bool) bool { return false }

func (d *textFieldDepNode) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	if vrc != nil {
		owner := d.depOwner()
		checkOwnerMatch(owner, requireVerifyReadApp(vrc), "TextFieldState")
	}
	return d.src.version
}

func (d *textFieldDepNode) depSubscribe(sub subscriber) { d.src.subs.add(sub) }

func (d *textFieldDepNode) depUnsubscribe(sub subscriber) { d.src.subs.remove(sub) }

// TextFieldState is the single authoritative reactive model for an editable
// text field, holding UTF-8 text, selection, affinity, incremental diff ring,
// and bounded undo/redo history.
type TextFieldState struct {
	ownerApp   *App
	textDep    textFieldDepNode
	selDep     textFieldDepNode
	historyDep textFieldDepNode

	text         string
	sel          TextSelection
	affinity     text.Affinity
	textRev      uint64
	pasteEditRev uint64
	diff         [editDiffRingCap]editDiffEntry
	undo         []undoEntry
	redo         []undoEntry
	undoBytes    int
	redoBytes    int
	lastMerge    editMergeKind

	lastCanUndo bool
	lastCanRedo bool
	inMutation  bool

	historyClearRev  uint64 // Public clears survive a rejected strict edit.
	coalesceBreakRev uint64 // Explicit merge barriers survive rollback.
	selMutationRev   uint64
}

// NewTextFieldState constructs an unbound TextFieldState initialized with initial.
// Invalid UTF-8 bytes in initial are replaced with U+FFFD.
func NewTextFieldState(initial string) *TextFieldState {
	if !utf8.ValidString(initial) {
		initial = strings.ToValidUTF8(initial, string(utf8.RuneError))
	}
	s := &TextFieldState{
		text: initial,
		sel:  CollapsedSelection(len(initial)),
	}
	s.initDeps()
	return s
}

func (s *TextFieldState) initDeps() {
	if s.textDep.host == nil {
		s.textDep.host = s
		s.selDep.host = s
		s.historyDep.host = s
	}
}

func (s *TextFieldState) bindApp(app *App, op string) {
	s.initDeps()
	bindOwnerApp(&s.ownerApp, app, op)
	s.textDep.src.ownerApp = s.ownerApp
	s.selDep.src.ownerApp = s.ownerApp
	s.historyDep.src.ownerApp = s.ownerApp
}

func (s *TextFieldState) readSourceRef(rc ReadContext, dep *textFieldDepNode, op string) {
	s.initDeps()
	readSourceDep(rc, dep, op)
}

func (s *TextFieldState) checkMutationAllowed(op string) {
	if s.inMutation {
		panic(lifecyclePhaseError{op: op, phase: "reentrant text mutation"})
	}
	checkWriteAllowed(s.ownerApp, op)
}

func (s *TextFieldState) findHostWindow() *Window {
	w, _, _ := s.findLiveHost()
	return w
}

func (s *TextFieldState) findLiveHost() (*Window, NodeID, *RenderNode) {
	if s == nil || s.ownerApp == nil {
		return nil, 0, nil
	}
	for _, w := range s.ownerApp.windows {
		if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil {
			continue
		}
		if nodeID, n, ok := w.pipeline.tree.hostsLiveTextFieldState(s); ok {
			return w, nodeID, n
		}
	}
	return nil, 0, nil
}

func (s *TextFieldState) withStrictPublicMutation(isHistoryOp bool, commit func() bool) bool {
	w, nodeID, n := s.findLiveHost()
	if n == nil {
		return commit()
	}
	ec := n.editableCold()
	if ec == nil || ec.spec.Controlled.Mode != ControlledTextStrict {
		return commit()
	}
	prevRev := s.textRev
	if b := &ec.strictBase; b.active && b.state == s {
		committed := commit()
		if s.textRev != prevRev {
			b.historyOnly = b.historyOnly && isHistoryOp
			b.historyPostRev = s.textRev
			if s.selMutationRev == b.postSelMutationRev {
				b.postEditSel, b.postEditAff = s.sel, s.affinity
			}
		}
		return committed
	}
	edit := &w.focus.activeEdit
	snap := strictFrameBaseline{
		state: s, baseText: s.text, baseSel: s.sel, baseAff: s.affinity,
		baseUndo: slices.Clone(s.undo), baseRedo: slices.Clone(s.redo),
		baseUndoBytes: s.undoBytes, baseRedoBytes: s.redoBytes, baseLastMerge: s.lastMerge,
		prevEditedSinceFocus: edit.nodeID == nodeID && edit.state == s && edit.editedSinceFocus,
		baseHistoryClearRev:  s.historyClearRev,
		postCoalesceBreakRev: s.coalesceBreakRev,
		historyOnly:          isHistoryOp,
	}
	committed := commit()
	if !committed || s.textRev == prevRev {
		return committed
	}
	snap.active = true
	snap.postEditSel, snap.postEditAff = s.sel, s.affinity
	snap.postSelMutationRev = s.selMutationRev
	if isHistoryOp {
		snap.historyPostRev = s.textRev
	}
	ec.strictBase = snap
	return true
}

func (s *TextFieldState) reportTextError(err error) {
	if s == nil || err == nil {
		return
	}
	if w := s.findHostWindow(); w != nil {
		w.reportWindowError(err)
		return
	}
	s.ownerApp.recordAppError(err)
}

// Text returns the current text and subscribes rc to text changes.
func (s *TextFieldState) Text(rc ReadContext) string {
	if s == nil {
		return ""
	}
	s.readSourceRef(rc, &s.textDep, "TextFieldState.Text")
	return s.text
}

// Selection returns the current selection and subscribes rc to selection changes.
func (s *TextFieldState) Selection(rc ReadContext) TextSelection {
	if s == nil {
		return TextSelection{}
	}
	s.readSourceRef(rc, &s.selDep, "TextFieldState.Selection")
	return s.sel
}

// CanUndo reports whether Undo would revert a change and subscribes rc to
// undo/redo availability flips.
func (s *TextFieldState) CanUndo(rc ReadContext) bool {
	if s == nil {
		return false
	}
	s.readSourceRef(rc, &s.historyDep, "TextFieldState.CanUndo")
	return len(s.undo) > 0
}

// CanRedo reports whether Redo would reapply a change and subscribes rc to
// undo/redo availability flips.
func (s *TextFieldState) CanRedo(rc ReadContext) bool {
	if s == nil {
		return false
	}
	s.readSourceRef(rc, &s.historyDep, "TextFieldState.CanRedo")
	return len(s.redo) > 0
}

// PeekText returns the current text without subscribing.
func (s *TextFieldState) PeekText() string {
	if s == nil {
		return ""
	}
	checkPeekAllowed(s.ownerApp, "TextFieldState.PeekText")
	return s.text
}

// PeekSelection returns the current selection without subscribing.
func (s *TextFieldState) PeekSelection() TextSelection {
	if s == nil {
		return TextSelection{}
	}
	checkPeekAllowed(s.ownerApp, "TextFieldState.PeekSelection")
	return s.sel
}

// PeekCanUndo reports whether Undo is available without subscribing.
func (s *TextFieldState) PeekCanUndo() bool {
	if s == nil {
		return false
	}
	checkPeekAllowed(s.ownerApp, "TextFieldState.PeekCanUndo")
	return len(s.undo) > 0
}

// PeekCanRedo reports whether Redo is available without subscribing.
func (s *TextFieldState) PeekCanRedo() bool {
	if s == nil {
		return false
	}
	checkPeekAllowed(s.ownerApp, "TextFieldState.PeekCanRedo")
	return len(s.redo) > 0
}

// SetText replaces the entire text, clamping selection to valid grapheme boundaries.
func (s *TextFieldState) SetText(value string) {
	if s == nil {
		panic(errNilTextFieldState)
	}
	s.checkMutationAllowed("TextFieldState.SetText")
	if !utf8.ValidString(value) {
		s.reportTextError(errInvalidUTF8Text)
		return
	}
	prevRev, prevSel := s.textRev, s.sel
	nextSel := clampAndSnapSelection(value, s.sel)
	s.withStrictPublicMutation(false, func() bool {
		changed, _ := s.commitChange(value, nextSel, editMergeNone)
		return changed
	})
	s.onProgrammaticMutationKind(s.textRev != prevRev, s.sel != prevSel)
}

// SetSelection updates the selection without altering text or recording undo history.
func (s *TextFieldState) SetSelection(sel TextSelection) {
	if s == nil {
		panic(errNilTextFieldState)
	}
	s.checkMutationAllowed("TextFieldState.SetSelection")
	if err := validateTextOffset(s.text, sel.Anchor); err != nil {
		s.reportTextError(err)
		return
	}
	if err := validateTextOffset(s.text, sel.Focus); err != nil {
		s.reportTextError(err)
		return
	}
	prevSel := s.sel
	nextSel := snapSelectionToGraphemes(s.text, sel)
	s.setSelectionInternal(nextSel, text.AffinityStrong)
	s.onProgrammaticMutationKind(false, s.sel != prevSel)
}

func (s *TextFieldState) bumpPasteEditRev() {
	s.pasteEditRev++
	if s.ownerApp == nil {
		return
	}
	for _, w := range s.ownerApp.windows {
		if w != nil && !w.closed && w.focus.activeEdit.state == s {
			w.pruneInvalidPasteQueue()
		}
	}
}

// setSelectionInternal is the single internal convergence point for selection
// updates (shared by SetSelection and Window.applyEditableSelection), ensuring
// any selection change increments pasteEditRev to invalidate in-flight pastes.
func (s *TextFieldState) setSelectionInternal(nextSel TextSelection, nextAff text.Affinity) (selChanged bool) {
	s.selMutationRev++
	s.breakUndoCoalescing()
	selChanged = nextSel != s.sel
	affChanged := nextAff != s.affinity
	if !selChanged && !affChanged {
		return false
	}
	s.sel = nextSel
	s.affinity = nextAff
	if selChanged {
		s.bumpPasteEditRev()
	}
	s.notifyDeps(false, true, false)
	return selChanged
}

// Replace replaces the UTF-8 byte range r with replacement and places the caret
// at the end of replacement.
func (s *TextFieldState) Replace(r TextRange, replacement string) {
	if s == nil {
		panic(errNilTextFieldState)
	}
	s.checkMutationAllowed("TextFieldState.Replace")
	if err := validateTextRange(s.text, r); err != nil {
		s.reportTextError(err)
		return
	}
	if !utf8.ValidString(replacement) {
		s.reportTextError(errInvalidUTF8Text)
		return
	}
	prevRev, prevSel := s.textRev, s.sel
	next := s.text[:r.Start] + replacement + s.text[r.End:]
	caret := snapToGraphemeBoundary(next, r.Start+len(replacement))
	s.withStrictPublicMutation(false, func() bool {
		changed, _ := s.commitChange(next, CollapsedSelection(caret), editMergeNone)
		return changed
	})
	s.onProgrammaticMutationKind(s.textRev != prevRev, s.sel != prevSel)
}

// Edit executes fn against an atomic staging buffer. Invalid offsets or ranges
// roll back the staged edits and report diagnostics after releasing the
// mutation lock.
func (s *TextFieldState) Edit(fn func(b *TextEditBuffer)) {
	if s == nil {
		panic(errNilTextFieldState)
	}
	s.checkMutationAllowed("TextFieldState.Edit")
	if fn == nil {
		s.onProgrammaticMutationKind(false, false)
		return
	}
	tok := pushActiveUIApp(s.ownerApp)
	defer popActiveUIApp(tok)
	buf := &TextEditBuffer{
		state: s,
		text:  s.text,
		sel:   s.sel,
	}
	s.inMutation = true
	func() {
		defer func() {
			buf.closed = true
			s.inMutation = false
		}()
		fn(buf)
	}()
	if buf.err != nil {
		s.reportTextError(buf.err)
		return
	}
	prevRev, prevSel := s.textRev, s.sel
	s.withStrictPublicMutation(false, func() bool {
		changed, _ := s.commitChange(buf.text, buf.sel, editMergeNone)
		return changed
	})
	s.onProgrammaticMutationKind(s.textRev != prevRev, s.sel != prevSel)
}

// Undo reverts the latest undo entry if present.
func (s *TextFieldState) Undo() bool {
	if s == nil {
		panic(errNilTextFieldState)
	}
	s.checkMutationAllowed("TextFieldState.Undo")
	prevRev, prevSel := s.textRev, s.sel
	ok := s.withStrictPublicMutation(true, s.undoInternal)
	s.onProgrammaticMutationKind(s.textRev != prevRev, s.sel != prevSel)
	return ok
}

func (s *TextFieldState) undoInternal() bool {
	if s == nil {
		panic(errNilTextFieldState)
	}
	s.checkMutationAllowed("TextFieldState.Undo")
	if len(s.undo) == 0 {
		return false
	}
	entry := s.undo[len(s.undo)-1]
	s.undo[len(s.undo)-1] = undoEntry{}
	s.undo = s.undo[:len(s.undo)-1]
	s.undoBytes -= entry.cost
	s.redo = append(s.redo, entry)
	s.redoBytes += entry.cost
	s.breakUndoCoalescing()

	newLen := entry.newBytes.Len()
	oldStr := entry.oldBytes.String()
	next := s.text[:entry.start] + oldStr + s.text[entry.start+newLen:]
	s.applyRestoredState(next, entry.start, entry.start+newLen, entry.start+len(oldStr), entry.oldSel, entry.oldAff)
	return true
}

// Redo reapplies the latest undone entry if present.
func (s *TextFieldState) Redo() bool {
	if s == nil {
		panic(errNilTextFieldState)
	}
	s.checkMutationAllowed("TextFieldState.Redo")
	prevRev, prevSel := s.textRev, s.sel
	ok := s.withStrictPublicMutation(true, s.redoInternal)
	s.onProgrammaticMutationKind(s.textRev != prevRev, s.sel != prevSel)
	return ok
}

func (s *TextFieldState) redoInternal() bool {
	if s == nil {
		panic(errNilTextFieldState)
	}
	s.checkMutationAllowed("TextFieldState.Redo")
	if len(s.redo) == 0 {
		return false
	}
	entry := s.redo[len(s.redo)-1]
	s.redo[len(s.redo)-1] = undoEntry{}
	s.redo = s.redo[:len(s.redo)-1]
	s.redoBytes -= entry.cost
	s.undo = append(s.undo, entry)
	s.undoBytes += entry.cost
	s.breakUndoCoalescing()

	oldLen := entry.oldBytes.Len()
	newStr := entry.newBytes.String()
	next := s.text[:entry.start] + newStr + s.text[entry.start+oldLen:]
	s.applyRestoredState(next, entry.start, entry.start+oldLen, entry.start+len(newStr), entry.newSel, entry.newAff)
	return true
}

// ClearHistory empties both undo and redo stacks and breaks coalescing.
func (s *TextFieldState) ClearHistory() {
	if s == nil {
		panic(errNilTextFieldState)
	}
	s.checkMutationAllowed("TextFieldState.ClearHistory")
	s.historyClearRev++
	s.clearHistoryStacks()
	if s.syncHistoryFlip() {
		s.notifyDeps(false, false, true)
	}
}

func (s *TextFieldState) clearHistoryStacks() {
	clear(s.undo)
	clear(s.redo)
	s.undo = nil
	s.redo = nil
	s.undoBytes = 0
	s.redoBytes = 0
	s.breakUndoCoalescing()
}

func (s *TextFieldState) breakUndoCoalescing() {
	if s != nil {
		s.lastMerge = editMergeNone
		s.coalesceBreakRev++
	}
}

func (s *TextFieldState) syncHistoryFlip() bool {
	canUndo := len(s.undo) > 0
	canRedo := len(s.redo) > 0
	flipped := canUndo != s.lastCanUndo || canRedo != s.lastCanRedo
	s.lastCanUndo = canUndo
	s.lastCanRedo = canRedo
	return flipped
}

func (s *TextFieldState) recordDiff(start, oldEnd, newEnd int) {
	s.textRev++
	s.diff[(s.textRev-1)%editDiffRingCap] = editDiffEntry{
		start:  start,
		oldEnd: oldEnd,
		newEnd: newEnd,
	}
}

func (s *TextFieldState) diffsSince(sinceRev uint64) (buf [editDiffRingCap]editDiffEntry, count int, ok bool) {
	if s == nil || sinceRev == s.textRev {
		return buf, 0, true
	}
	if sinceRev > s.textRev || s.textRev-sinceRev > editDiffRingCap {
		return buf, 0, false
	}
	count = int(s.textRev - sinceRev)
	for i := range count {
		rev := sinceRev + uint64(i) + 1
		buf[i] = s.diff[(rev-1)%editDiffRingCap]
	}
	return buf, count, true
}

func (s *TextFieldState) applyRestoredState(next string, start, oldEnd, newEnd int, sel TextSelection, aff text.Affinity) {
	textChanged := next != s.text
	selChanged := sel != s.sel
	s.text = next
	s.sel = sel
	s.affinity = aff
	if textChanged {
		s.recordDiff(start, oldEnd, newEnd)
	}
	if textChanged || selChanged {
		s.bumpPasteEditRev()
	}
	histFlipped := s.syncHistoryFlip()
	s.notifyDeps(textChanged, selChanged, histFlipped)
}

func (s *TextFieldState) commitChange(nextText string, nextSel TextSelection, merge editMergeKind) (textChanged, selChanged bool) {
	return s.commitChangeWithPasteRev(nextText, nextSel, merge, true)
}

func (s *TextFieldState) commitChangeWithPasteRev(nextText string, nextSel TextSelection, merge editMergeKind, bumpPasteRev bool) (textChanged, selChanged bool) {
	textChanged = nextText != s.text
	selChanged = nextSel != s.sel
	affChanged := s.affinity != text.AffinityStrong
	if !textChanged && !selChanged && !affChanged {
		return false, false
	}
	oldText, oldSel, oldAff := s.text, s.sel, s.affinity
	var start, oldEnd, newEnd int
	if textChanged {
		start, oldEnd, newEnd = computeTextDiff(oldText, nextText)
	}
	s.text = nextText
	s.sel = nextSel
	s.affinity = text.AffinityStrong
	if textChanged {
		s.recordDiff(start, oldEnd, newEnd)
		s.pushUndo(start, oldText[start:oldEnd], nextText[start:newEnd], oldSel, nextSel, oldAff, text.AffinityStrong, merge)
	} else {
		s.breakUndoCoalescing()
	}
	if bumpPasteRev && (textChanged || selChanged) {
		s.bumpPasteEditRev()
	}
	histFlipped := s.syncHistoryFlip()
	s.notifyDeps(textChanged, selChanged || affChanged, histFlipped)
	return textChanged, selChanged
}

// commitControlledProjection publishes a verified frame without running input
// filters or edit callbacks. History tracks visible edits, while the diff ring
// tracks every actual change to the backing document.
func (s *TextFieldState) commitControlledProjection(proj editableFrameProjection, base *strictFrameBaseline, textSub, selSub *nodeSubscriber) (textMutated, selMutated bool) {
	textMutated, selMutated = proj.changesText(), proj.changesSel()
	oldSel := s.sel
	var start, oldEnd, newEnd int
	if textMutated {
		start, oldEnd, newEnd = computeTextDiff(s.text, proj.text)
		s.recordDiff(start, oldEnd, newEnd)
	}
	switch proj.kind {
	case controlledProjStrictClear:
		s.clearHistoryStacks()
	case controlledProjStrictRevert:
		s.undo, s.redo = slices.Clone(base.baseUndo), slices.Clone(base.baseRedo)
		s.undoBytes, s.redoBytes = base.baseUndoBytes, base.baseRedoBytes
		if s.coalesceBreakRev == base.postCoalesceBreakRev && base.baseLastMerge != editMergeNone {
			s.lastMerge = base.baseLastMerge
		} else {
			s.breakUndoCoalescing()
		}
	case controlledProjStrictRewrite:
		s.undo, s.undoBytes = slices.Clone(base.baseUndo), base.baseUndoBytes
		start, oldEnd, newEnd = computeTextDiff(base.baseText, proj.text)
		s.pushUndo(start, base.baseText[start:oldEnd], proj.text[start:newEnd], base.baseSel, proj.sel, base.baseAff, proj.aff, editMergeNone)
	case controlledProjSync:
		s.pushUndo(start, s.text[start:oldEnd], proj.text[start:newEnd], oldSel, proj.sel, s.affinity, proj.aff, editMergeNone)
	default:
		// Initial text has no user-visible predecessor.
	}
	s.text, s.sel, s.affinity = proj.text, proj.sel, proj.aff
	if textMutated || proj.sel != oldSel {
		s.bumpPasteEditRev()
	}
	s.notifyDepsExcluding(textMutated, selMutated, s.syncHistoryFlip(), textSub, selSub)
	return textMutated, selMutated
}

func (s *TextFieldState) pushUndo(start int, oldSeg, newSeg string, oldSel, newSel TextSelection, oldAff, newAff text.Affinity, merge editMergeKind) {
	clear(s.redo)
	s.redo = nil
	s.redoBytes = 0

	cost := len(oldSeg) + len(newSeg)
	if cost > undoMaxBytes {
		s.clearHistoryStacks()
		return
	}
	if merge != editMergeNone && s.lastMerge == merge && len(s.undo) > 0 {
		if s.tryCoalesceUndo(start, oldSeg, newSeg, oldSel, newSel, newAff) {
			s.evictUndoBudget()
			return
		}
	}
	entry := undoEntry{
		start:    start,
		oldBytes: makeEditBytes(oldSeg),
		newBytes: makeEditBytes(newSeg),
		oldSel:   oldSel,
		newSel:   newSel,
		oldAff:   oldAff,
		newAff:   newAff,
		cost:     cost,
	}
	s.undo = append(s.undo, entry)
	s.undoBytes += cost
	if merge == editMergeNone {
		s.breakUndoCoalescing()
	} else {
		s.lastMerge = merge
	}
	s.evictUndoBudget()
}

func (s *TextFieldState) tryCoalesceUndo(start int, oldSeg, newSeg string, oldSel, newSel TextSelection, newAff text.Affinity) bool {
	top := &s.undo[len(s.undo)-1]
	if oldSel != top.newSel {
		return false
	}
	topNewEnd := top.start + top.newBytes.Len()
	var mergedStart int
	var mergedOld, mergedNew string
	switch s.lastMerge {
	case editMergeInsert:
		if len(oldSeg) != 0 || start != topNewEnd {
			return false
		}
		mergedStart = top.start
		mergedOld = top.oldBytes.String()
		mergedNew = top.newBytes.String() + newSeg
	case editMergeBackspace:
		if len(newSeg) != 0 || start+len(oldSeg) != top.start || top.newBytes.Len() != 0 {
			return false
		}
		mergedStart = start
		mergedOld = oldSeg + top.oldBytes.String()
		mergedNew = top.newBytes.String()
	case editMergeDelete:
		if len(newSeg) != 0 || start != top.start || top.newBytes.Len() != 0 {
			return false
		}
		mergedStart = top.start
		mergedOld = top.oldBytes.String() + oldSeg
		mergedNew = top.newBytes.String()
	default:
		return false
	}
	mergedCost := len(mergedOld) + len(mergedNew)
	if mergedCost > undoMaxBytes {
		s.clearHistoryStacks()
		return true
	}
	s.undoBytes += mergedCost - top.cost
	top.start = mergedStart
	top.oldBytes = makeEditBytes(mergedOld)
	top.newBytes = makeEditBytes(mergedNew)
	top.newSel = newSel
	top.newAff = newAff
	top.cost = mergedCost
	return true
}

func (s *TextFieldState) evictUndoBudget() {
	drop := 0
	for drop < len(s.undo) && (len(s.undo)-drop > undoMaxSteps || s.undoBytes+s.redoBytes > undoMaxBytes) {
		s.undoBytes -= s.undo[drop].cost
		drop++
	}
	if drop == 0 {
		return
	}
	remain := copy(s.undo, s.undo[drop:])
	clear(s.undo[remain:])
	s.undo = s.undo[:remain]
}

func (s *TextFieldState) notifyDeps(textChanged, selChanged, histFlipped bool) {
	s.notifyDepsExcluding(textChanged, selChanged, histFlipped, nil, nil)
}

// The host has already rendered its projection. Other readers still need
// invalidation, including those observing changes to undo availability.
func (s *TextFieldState) notifyDepsExcluding(textChanged, selChanged, histFlipped bool, textSub, selSub *nodeSubscriber) {
	if textChanged {
		s.textDep.src.version++
	}
	if selChanged {
		s.selDep.src.version++
	}
	if histFlipped {
		s.historyDep.src.version++
	}
	tLen := 0
	if textChanged {
		tLen = s.textDep.src.subs.len()
	}
	sLen := 0
	if selChanged {
		sLen = s.selDep.src.subs.len()
	}
	hLen := 0
	if histFlipped {
		hLen = s.historyDep.src.subs.len()
	}
	if tLen == 0 && sLen == 0 && hLen == 0 {
		return
	}
	// Fast zero-allocation path when only inline nodeSubscribers are attached.
	tFast := tLen == 0 || s.textDep.src.subs.notifyNodeSubsOnlyExcluding(textSub)
	sFast := sLen == 0 || s.selDep.src.subs.notifyNodeSubsOnlyExcluding(selSub)
	if hLen == 0 && tFast && sFast {
		return
	}
	pass := newNotifyPass(s.ownerApp)
	completed := false
	defer func() {
		if pass.hasPending() {
			pass.finishOnExit(completed)
		}
	}()
	if !tFast {
		s.textDep.src.subs.notifyExcluding(&pass, true, textSub)
	}
	if !sFast {
		s.selDep.src.subs.notifyExcluding(&pass, true, selSub)
	}
	if hLen > 0 {
		s.historyDep.src.subs.notify(&pass, true)
	}
	completed = true
}

func (s *TextFieldState) runInputFilter(filter InputFilter, ch TextEditChange) (filtered string, filteredSel TextSelection, ok bool, err error) {
	s.inMutation = true
	func() {
		defer func() {
			s.inMutation = false
		}()
		filtered, filteredSel, ok = filter(ch)
	}()
	if !ok {
		return "", TextSelection{}, false, nil
	}
	if !utf8.ValidString(filtered) {
		return "", TextSelection{}, false, errInvalidUTF8Text
	}
	return filtered, filteredSel, true, nil
}

type preparedFilteredEdit struct {
	oldText         string
	oldSel          TextSelection
	oldTextRev      uint64
	oldPasteEditRev uint64
	finalText       string
	finalSel        TextSelection
	accepted        bool
	changed         bool
}

func (s *TextFieldState) prepareFilteredCandidate(
	oldText string, oldSel TextSelection,
	editRange TextRange, inserted, rawNew string, rawSel TextSelection,
	filter InputFilter, multiLine, allowTab bool,
) (preparedFilteredEdit, error) {
	prep := preparedFilteredEdit{
		oldText:         oldText,
		oldSel:          oldSel,
		oldTextRev:      s.textRev,
		oldPasteEditRev: s.pasteEditRev,
	}
	finalText, finalSel := rawNew, rawSel
	if filter != nil {
		filtered, filteredSel, ok, err := s.runInputFilter(filter, TextEditChange{
			OldText:      oldText,
			OldSelection: oldSel,
			Range:        editRange,
			Inserted:     inserted,
			NewText:      rawNew,
			NewSelection: rawSel,
		})
		if err != nil {
			return prep, err
		}
		if !ok {
			return prep, nil
		}
		if filtered != rawNew {
			finalText, finalSel = sanitizeText(filtered, filteredSel, multiLine, allowTab)
		} else {
			finalSel = filteredSel
		}
	}
	finalSel = clampAndSnapSelection(finalText, finalSel)
	prep.finalText = finalText
	prep.finalSel = finalSel
	prep.accepted = true
	prep.changed = finalText != oldText || finalSel != oldSel
	return prep, nil
}

func (s *TextFieldState) prepareFilteredEdit(r TextRange, inserted string, filter InputFilter, multiLine, allowTab bool) (preparedFilteredEdit, error) {
	s.checkMutationAllowed("TextFieldState.applyFilteredEdit")
	if !utf8.ValidString(inserted) {
		return preparedFilteredEdit{}, errInvalidUTF8Text
	}
	oldText, oldSel := s.text, s.sel
	cleanInserted, _ := sanitizeText(inserted, TextSelection{}, multiLine, allowTab)
	rawNew := oldText[:r.Start] + cleanInserted + oldText[r.End:]
	rawSel := CollapsedSelection(r.Start + len(cleanInserted))
	return s.prepareFilteredCandidate(oldText, oldSel, r, cleanInserted, rawNew, rawSel, filter, multiLine, allowTab)
}

func (s *TextFieldState) commitPreparedEdit(prep preparedFilteredEdit, merge editMergeKind) (textChanged, selChanged bool) {
	if !prep.accepted || !prep.changed {
		return false, false
	}
	return s.commitChangeWithPasteRev(prep.finalText, prep.finalSel, merge, true)
}

func (s *TextFieldState) commitPreparedEditKeepPasteRev(prep preparedFilteredEdit, merge editMergeKind) (textChanged, selChanged bool) {
	if !prep.accepted || !prep.changed {
		return false, false
	}
	return s.commitChangeWithPasteRev(prep.finalText, prep.finalSel, merge, false)
}

func (s *TextFieldState) applyFilteredEdit(r TextRange, inserted string, filter InputFilter, multiLine, allowTab bool, merge editMergeKind) (textChanged, selChanged, accepted bool, err error) {
	prep, err := s.prepareFilteredEdit(r, inserted, filter, multiLine, allowTab)
	if err != nil || !prep.accepted {
		return false, false, false, err
	}
	tChanged, sChanged := s.commitPreparedEdit(prep, merge)
	return tChanged, sChanged, true, nil
}

func (s *TextFieldState) applyBlockIndent(sel TextSelection, outdent, multiLine bool, filter InputFilter) (textChanged, selChanged, accepted bool, err error) {
	s.checkMutationAllowed("TextFieldState.applyBlockIndent")
	oldText, oldSel := s.text, s.sel
	rawNew, rawSel, editRange, inserted, changed := indentSelectionLines(oldText, sel, outdent)
	if !changed {
		return false, false, true, nil
	}
	prep, err := s.prepareFilteredCandidate(oldText, oldSel, editRange, inserted, rawNew, rawSel, filter, multiLine, true)
	if err != nil || !prep.accepted {
		return false, false, false, err
	}
	tChanged, sChanged := s.commitPreparedEdit(prep, editMergeNone)
	return tChanged, sChanged, true, nil
}

func containsLineBreak(s string) bool {
	for _, r := range s {
		if text.IsLineBreak(r) {
			return true
		}
	}
	return false
}

func hardLineBoundsAt(s string, pos int) (start, lineEnd, nextStart int) {
	start, lineEnd = currentHardLineBounds(s, pos)
	nextStart = lineEnd
	if nextStart < len(s) {
		r, sz := utf8.DecodeRuneInString(s[nextStart:])
		if r == '\r' && nextStart+1 < len(s) && s[nextStart+1] == '\n' {
			nextStart += 2
		} else if text.IsLineBreak(r) {
			nextStart += sz
		}
	}
	return start, lineEnd, nextStart
}

func indentSelectionLines(s string, sel TextSelection, outdent bool) (newText string, newSel TextSelection, editRange TextRange, inserted string, changed bool) {
	rng := sel.Range()
	firstStart, _, _ := hardLineBoundsAt(s, rng.Start)
	var b strings.Builder
	b.Grow(len(s) + 8)
	b.WriteString(s[:firstStart])
	origStart, origEnd := rng.Start, rng.End
	deltaStart, deltaEnd := 0, 0
	var editEnd int
	cursor := firstStart
	for {
		lineStart, lineEnd, nextStart := hardLineBoundsAt(s, cursor)
		b.WriteString(s[cursor:lineStart])
		var d int
		if outdent {
			if lineStart < lineEnd && s[lineStart] == '\t' {
				changed = true
				d = -1
				b.WriteString(s[lineStart+1 : nextStart])
			} else {
				b.WriteString(s[lineStart:nextStart])
			}
		} else {
			changed = true
			d = 1
			b.WriteByte('\t')
			b.WriteString(s[lineStart:nextStart])
		}
		if d != 0 {
			if origStart > lineStart {
				deltaStart += d
			}
			if origEnd > lineStart {
				deltaEnd += d
			}
		}
		editEnd = nextStart
		cursor = nextStart
		if cursor >= len(s) || cursor >= rng.End {
			break
		}
	}
	if !changed {
		return s, sel, TextRange{}, "", false
	}
	seg := b.String()[firstStart:]
	b.WriteString(s[editEnd:])
	mappedStart := origStart + deltaStart
	mappedEnd := origEnd + deltaEnd
	if sel.Anchor <= sel.Focus {
		newSel = TextSelection{Anchor: mappedStart, Focus: mappedEnd}
	} else {
		newSel = TextSelection{Anchor: mappedEnd, Focus: mappedStart}
	}
	return b.String(), newSel, TextRange{Start: firstStart, End: editEnd}, seg, true
}

// computeTextDiff finds the minimal differing slices oldText[start:oldEnd] and
// newText[start:newEnd] aligned to UTF-8 rune boundaries without overlap.
func computeTextDiff(oldText, newText string) (start, oldEnd, newEnd int) {
	minLen := min(len(oldText), len(newText))
	for start < minLen && oldText[start] == newText[start] {
		start++
	}
	oldEnd, newEnd = len(oldText), len(newText)
	for oldEnd > start && newEnd > start && oldText[oldEnd-1] == newText[newEnd-1] {
		oldEnd--
		newEnd--
	}
	for start > 0 && ((start < len(oldText) && !utf8.RuneStart(oldText[start])) || (start < len(newText) && !utf8.RuneStart(newText[start]))) {
		start--
	}
	for (oldEnd < len(oldText) && !utf8.RuneStart(oldText[oldEnd])) || (newEnd < len(newText) && !utf8.RuneStart(newText[newEnd])) {
		oldEnd++
		newEnd++
	}
	return start, oldEnd, newEnd
}

func alignOffsetToRuneStart(s string, off int) int {
	off = min(max(off, 0), len(s))
	for off > 0 && off < len(s) && !utf8.RuneStart(s[off]) {
		off--
	}
	return off
}

func sanitizeText(s string, sel TextSelection, multiLine, allowTab bool) (string, TextSelection) {
	anchor := alignOffsetToRuneStart(s, sel.Anchor)
	focus := alignOffsetToRuneStart(s, sel.Focus)
	if !segmentNeedsSanitize(s, multiLine, allowTab) {
		return s, TextSelection{Anchor: anchor, Focus: focus}
	}
	var b strings.Builder
	b.Grow(len(s))
	anchorOut := anchor
	focusOut := focus
	if anchor == len(s) {
		anchorOut = -1
	}
	if focus == len(s) {
		focusOut = -1
	}
	for i := 0; i < len(s); {
		r0, sz := utf8.DecodeRuneInString(s[i:])
		repl := ""
		if r0 == '\r' && i+1 < len(s) && s[i+1] == '\n' {
			sz = 2
			if multiLine {
				repl = "\n"
			}
		} else if multiLine && (r0 == '\r' || r0 == '\n') {
			repl = "\n"
		} else if allowTab && r0 == '\t' {
			repl = "\t"
		} else if !text.IsLineBreak(r0) && !unicode.IsControl(r0) {
			repl = s[i : i+sz]
		}
		mapped := b.Len()
		if anchor >= i && anchor < i+sz {
			anchorOut = mapped
		}
		if focus >= i && focus < i+sz {
			focusOut = mapped
		}
		b.WriteString(repl)
		i += sz
	}
	if anchorOut == -1 {
		anchorOut = b.Len()
	}
	if focusOut == -1 {
		focusOut = b.Len()
	}
	return b.String(), TextSelection{Anchor: anchorOut, Focus: focusOut}
}

func segmentNeedsSanitize(seg string, multiLine, allowTab bool) bool {
	for i := 0; i < len(seg); {
		r, sz := utf8.DecodeRuneInString(seg[i:])
		if r == '\t' && allowTab {
			i += sz
			continue
		}
		if multiLine {
			if r == '\r' || (r != '\n' && (text.IsLineBreak(r) || unicode.IsControl(r))) {
				return true
			}
		} else if text.IsLineBreak(r) || unicode.IsControl(r) {
			return true
		}
		i += sz
	}
	return false
}

func validateTextOffset(s string, off int) error {
	if off < 0 || off > len(s) {
		return errInvalidTextOffset
	}
	if off > 0 && off < len(s) && !utf8.RuneStart(s[off]) {
		return errInvalidTextOffset
	}
	return nil
}

func validateTextRange(s string, r TextRange) error {
	if r.Start < 0 || r.End < r.Start || r.End > len(s) {
		return errInvalidTextRange
	}
	if (r.Start > 0 && r.Start < len(s) && !utf8.RuneStart(s[r.Start])) ||
		(r.End > 0 && r.End < len(s) && !utf8.RuneStart(s[r.End])) {
		return errInvalidTextRange
	}
	return nil
}

func snapToGraphemeBoundary(s string, off int) int {
	off = alignOffsetToRuneStart(s, off)
	if off == 0 || off == len(s) {
		return off
	}
	prev := text.PrevGrapheme(s, off)
	next := text.NextGrapheme(s, prev)
	if next == off {
		return off
	}
	if off-prev <= next-off {
		return prev
	}
	return next
}

func snapSelectionToGraphemes(s string, sel TextSelection) TextSelection {
	return TextSelection{
		Anchor: snapToGraphemeBoundary(s, sel.Anchor),
		Focus:  snapToGraphemeBoundary(s, sel.Focus),
	}
}

func clampAndSnapSelection(s string, sel TextSelection) TextSelection {
	return snapSelectionToGraphemes(s, sel)
}

const secureMaskBullet = "\u2022"

// lineBreakEntry maps one replaced span of a single-line document to its
// displayed replacement.
type lineBreakEntry struct {
	origOff int
	projOff int
	origLen int
	projLen int
}

// projectSingleLine returns the displayed form of s. An obscured document shows
// one bullet per grapheme cluster; a plain one only replaces line breaks.
func projectSingleLine(s string, obscured bool) (proj string, breakMap []lineBreakEntry) {
	if obscured {
		return projectObscured(s)
	}
	first := -1
	for i, r := range s {
		if text.IsLineBreak(r) {
			first = i
			break
		}
	}
	if first < 0 {
		return s, nil
	}
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s[:first])
	for i := first; i < len(s); {
		r, sz := utf8.DecodeRuneInString(s[i:])
		if !text.IsLineBreak(r) {
			b.WriteString(s[i : i+sz])
			i += sz
			continue
		}
		origLen := sz
		if r == '\r' && i+1 < len(s) && s[i+1] == '\n' {
			origLen = 2
		}
		breakMap = append(breakMap, lineBreakEntry{
			origOff: i,
			projOff: b.Len(),
			origLen: origLen,
			projLen: 1,
		})
		b.WriteByte(singleLineBreakSentinel)
		i += origLen
	}
	return b.String(), breakMap
}

func projectObscured(s string) (proj string, breakMap []lineBreakEntry) {
	if s == "" {
		return "", nil
	}
	clusters := 0
	text.ForEachGrapheme(s, func(_, _ int) bool {
		clusters++
		return true
	})
	breakMap = make([]lineBreakEntry, 0, clusters)
	text.ForEachGrapheme(s, func(start, end int) bool {
		breakMap = append(breakMap, lineBreakEntry{
			origOff: start,
			projOff: len(breakMap) * len(secureMaskBullet),
			origLen: end - start,
			projLen: len(secureMaskBullet),
		})
		return true
	})
	return strings.Repeat(secureMaskBullet, clusters), breakMap
}

// origToProjOffset requires an offset inside the document; an offset within a
// replaced span maps to the start of its replacement.
func origToProjOffset(orig int, breakMap []lineBreakEntry) int {
	idx := sort.Search(len(breakMap), func(i int) bool {
		return breakMap[i].origOff+breakMap[i].origLen > orig
	})
	if idx < len(breakMap) && orig >= breakMap[idx].origOff {
		return breakMap[idx].projOff
	}
	if idx == 0 {
		return orig
	}
	prev := breakMap[idx-1]
	return prev.projOff + prev.projLen + (orig - (prev.origOff + prev.origLen))
}

// projToOrigOffset is the inverse of origToProjOffset for displayed offsets.
func projToOrigOffset(proj int, breakMap []lineBreakEntry) int {
	idx := sort.Search(len(breakMap), func(i int) bool {
		return breakMap[i].projOff+breakMap[i].projLen > proj
	})
	if idx < len(breakMap) && proj >= breakMap[idx].projOff {
		return breakMap[idx].origOff
	}
	if idx == 0 {
		return proj
	}
	prev := breakMap[idx-1]
	return prev.origOff + prev.origLen + (proj - (prev.projOff + prev.projLen))
}
