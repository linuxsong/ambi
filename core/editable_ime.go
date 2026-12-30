package core

import (
	"math"
	"slices"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

const (
	imeInlineClauseCap         = 4
	maxIMELifecycleConvergeItr = 16
)

var nextIMESession atomic.Uint64

// allocIMESession allocates a process-wide monotonic non-zero IME session token.
// Exhausting math.MaxUint64 fails closed by returning 0 rather than wrapping.
func allocIMESession() uint64 {
	for {
		cur := nextIMESession.Load()
		if cur == math.MaxUint64 {
			return 0
		}
		next := cur + 1
		if nextIMESession.CompareAndSwap(cur, next) {
			return next
		}
	}
}

type imeComposition struct {
	active        bool
	nodeID        NodeID
	statePtr      *TextFieldState
	text          string
	selStart      int
	selEnd        int
	hasSelection  bool
	rev           uint64
	clauseCount   int
	inlineClauses [imeInlineClauseCap]platform.PreeditClause
	heapClauses   []platform.PreeditClause
}

func (c *imeComposition) clauses() []platform.PreeditClause {
	if c == nil || c.clauseCount == 0 {
		return nil
	}
	if c.heapClauses != nil {
		return c.heapClauses[:c.clauseCount]
	}
	return c.inlineClauses[:c.clauseCount]
}

func (c *imeComposition) clear() {
	rev := c.rev
	*c = imeComposition{rev: rev}
}

func (c *imeComposition) setClauses(src []platform.PreeditClause, textStr string) {
	n := normalizeIMEClauses(c.inlineClauses[:0], &c.heapClauses, src, textStr)
	c.clauseCount = n
	if n <= imeInlineClauseCap {
		c.heapClauses = nil
	}
}

func normalizeIMEClauses(inline []platform.PreeditClause, heapOut *[]platform.PreeditClause, src []platform.PreeditClause, textStr string) int {
	if len(src) == 0 || textStr == "" {
		*heapOut = nil
		return 0
	}
	var stack [imeInlineClauseCap]platform.PreeditClause
	var buf []platform.PreeditClause
	if len(src) <= imeInlineClauseCap {
		buf = stack[:0]
	} else {
		buf = make([]platform.PreeditClause, 0, len(src))
	}
	sorted := true
	for _, cl := range src {
		s := alignOffsetToRuneStart(textStr, cl.Start)
		e := alignOffsetToRuneStart(textStr, cl.End)
		if s >= e {
			continue
		}
		norm := platform.PreeditClause{Start: s, End: e, Style: cl.Style}
		if k := len(buf) - 1; k >= 0 && (norm.Start < buf[k].Start || (norm.Start == buf[k].Start && norm.End < buf[k].End)) {
			sorted = false
		}
		buf = append(buf, norm)
	}
	if len(buf) == 0 {
		*heapOut = nil
		return 0
	}
	if !sorted {
		slices.SortFunc(buf, compareIMEClause)
	}
	out := buf[:0]
	prevEnd := 0
	for _, cl := range buf {
		if cl.Start < prevEnd {
			cl.Start = prevEnd
		}
		if cl.Start >= cl.End {
			continue
		}
		out = append(out, cl)
		prevEnd = cl.End
	}
	if len(out) <= imeInlineClauseCap {
		copy(inline[:cap(inline)], out)
		*heapOut = nil
		return len(out)
	}
	*heapOut = slices.Clone(out)
	return len(out)
}

func compareIMEClause(a, b platform.PreeditClause) int {
	if a.Start != b.Start {
		if a.Start < b.Start {
			return -1
		}
		return 1
	}
	if a.End < b.End {
		return -1
	}
	if a.End > b.End {
		return 1
	}
	return 0
}

type verifyIMESnapshot struct {
	active       bool
	nodeID       NodeID
	statePtr     *TextFieldState
	text         string
	selStart     int
	selEnd       int
	hasSelection bool
	multiline    bool
	rev          uint64
	clauses      []platform.PreeditClause
}

type imeHostSink interface {
	SetTextInput(ti *platform.TextInput)
}

type imeHostState struct {
	commitOnBlurSet bool
	commitOnBlur    bool
	sink            imeHostSink
}

type imeSessionBinding struct {
	id        uint64
	nodeID    NodeID
	statePtr  *TextFieldState
	secure    bool
	multiline bool
}

type imeTextInputSync struct {
	active            bool
	session           uint64
	nodeID            NodeID
	statePtr          *TextFieldState
	fieldID           string
	x, y, w, h        float32
	caretX            float32
	caretY            float32
	caretH            float32
	textRev           uint64
	textLen           int
	selStart          int
	selEnd            int
	selectionReversed bool
	multiline         bool
	secure            bool
	selecting         bool
}

type imeSyncState struct {
	lastSynced     imeTextInputSync
	published      platform.TextInput
	syncDirty      bool
	inPlatformSync bool
	pendingCause   platform.TextChangeCause
}

type imeQueryCacheKey struct {
	nodeID     NodeID
	statePtr   *TextFieldState
	textRev    uint64
	sel        TextSelection
	aff        text.Affinity
	preeditRev uint64
	layoutKey  editableLayoutKey
	contentW   float32
	contentH   float32
	textAlign  Align
}

type imeQueryCache struct {
	valid    bool
	key      imeQueryCacheKey
	doc      string
	para     *text.Paragraph
	breakMap []lineBreakEntry
	blocks   *text.Blocks
}

func (c *imeQueryCache) clear() {
	if c == nil || !c.valid {
		return
	}
	*c = imeQueryCache{}
}

type windowIMEState struct {
	comp                 imeComposition
	session              imeSessionBinding
	externalInvalidation uint64
	editSeq              uint64
	exitCommitSession    uint64
	inIMEEdit            bool
	sync                 imeSyncState
	host                 imeHostState
	queryCache           imeQueryCache
	lifeDepth            int
	desiredHidden        bool
	desiredActive        bool
}

type imeInputOp uint8

const (
	imeOpPreedit imeInputOp = iota + 1
	imeOpCommit
	imeOpSelect
	imeOpBatchEdit
	imeOpReplaceText
	imeOpSelectText
)

type pendingIMEInput struct {
	op           imeInputOp
	session      uint64
	extSeq       uint64
	editSeq      uint64
	targetNodeID NodeID
	statePtr     *TextFieldState
	focusSeq     uint64

	preedit platform.PreeditEvent
	commit  platform.IMECommitEvent
	sel     platform.IMESelectEvent
	batch   platform.IMEBatchEditEvent
	text    string
	start   int
	end     int
}

type compEndMode uint8

const (
	compEndDiscard compEndMode = iota
	compEndCommit
	compEndByPolicy
)

type deferredIMECommitSel struct {
	active bool
	nodeID NodeID
	state  *TextFieldState
	oldSel TextSelection
	now    time.Time
}

func (d *deferredIMECommitSel) matchesTarget(target *RenderNode) bool {
	if d == nil || !d.active || target == nil {
		return false
	}
	ec := target.editableCold()
	return ec != nil && d.nodeID == target.id && d.state == ec.state
}

// editableIsSecure is the single source of truth for whether an editable node
// carries secure/password semantics (D4669 Q7).
func editableIsSecure(n *RenderNode) bool {
	if n == nil || n.cold == nil || n.cold.semantics == nil {
		return false
	}
	return n.cold.semantics.spec.secure
}

func editablePrivacyBlocked(n *RenderNode) bool {
	if n == nil || n.flags&flagRedacted != 0 {
		return true
	}
	ec := n.editableCold()
	return ec == nil || ec.redacted
}

func canPublishTextInput(t *treeStore, n *RenderNode) bool {
	if n == nil || n.kind != kindEditableText || !canReceiveFocus(t, n) || editablePrivacyBlocked(n) {
		return false
	}
	ec := n.editableCold()
	return ec != nil && ec.state != nil && !ec.spec.ReadOnly
}

func canAcceptIME(t *treeStore, n *RenderNode) bool {
	return canPublishTextInput(t, n) && !editableIsSecure(n)
}

func canAcceptIMEForCommit(n *RenderNode, expectedState *TextFieldState) bool {
	if nodeFocusPruned(n) || n.kind != kindEditableText || editablePrivacyBlocked(n) || editableIsSecure(n) {
		return false
	}
	ec := n.editableCold()
	return ec != nil && ec.state == expectedState && expectedState != nil && !ec.spec.ReadOnly
}

func isAllowedSecureIMECommit(ev platform.IMECommitEvent) bool {
	return !ev.FromComposition &&
		!ev.HasNextPreedit &&
		!ev.HasReplaceRange &&
		ev.DeleteBefore == 0 &&
		ev.DeleteAfter == 0 &&
		ev.Text != ""
}

func alignOffsetToRuneEnd(s string, off int) int {
	if off <= 0 {
		return 0
	}
	if off >= len(s) {
		return len(s)
	}
	for off < len(s) && !utf8.RuneStart(s[off]) {
		off++
	}
	return off
}

// imeFieldID mirrors AXNode.ID (effectiveAXID): read semIDByNode only when
// !t.ids.dirty, otherwise fall back to anonAXIDByNode, returning "" when absent.
func imeFieldID(t *treeStore, n *RenderNode) string {
	if t == nil || n == nil || !n.id.Valid() {
		return ""
	}
	if !t.ids.dirty {
		if id := t.ids.semIDByNode[n.id]; id != "" {
			return id
		}
	}
	return t.sem.anonAXIDByNode[n.id]
}

// imeCaretAnchor returns the canonical document byte offset and affinity for
// caret rendering, TextRect, IMEAnchorRect, and M2.5-editor AnchorCaretRef.
func imeCaretAnchor(state *TextFieldState, comp *imeComposition) (int, text.Affinity) {
	if state == nil {
		return 0, text.AffinityStrong
	}
	if comp != nil && comp.active {
		return state.sel.Range().Start + comp.selEnd, text.AffinityStrong
	}
	return state.sel.Focus, state.affinity
}

func composeIMEText(base string, sel TextSelection, preedit string) string {
	if preedit == "" {
		return base
	}
	rng := sel.Range()
	return base[:rng.Start] + preedit + base[rng.End:]
}

func (w *Window) hasPendingFocusLeaving(id NodeID) bool {
	if w == nil || !id.Valid() {
		return true
	}
	p := w.focus.pending
	switch p.kind {
	case focusIntentNone:
		return false
	case focusIntentBlur:
		return true
	case focusIntentNode:
		return p.nodeID != id
	case focusIntentRef:
		if w.pipeline == nil || w.pipeline.tree == nil || p.ref == nil {
			return true
		}
		return w.pipeline.tree.refs[p.ref] != id
	default:
		return false
	}
}

func (w *Window) isIMEComposingNode(id NodeID) bool {
	if w == nil || w.closed || !id.Valid() || !w.ime.comp.active || w.ime.comp.nodeID != id {
		return false
	}
	if w.pipeline == nil || w.pipeline.tree == nil {
		return false
	}
	t := w.pipeline.tree
	fn := t.arena.resolve(id)
	if !canAcceptIME(t, fn) || fn.cold.editable.state != w.ime.comp.statePtr {
		return false
	}
	return w.focus.nodeID == id && !w.hasPendingFocusLeaving(id)
}

type imeCompView struct {
	active       bool
	text         string
	selStart     int
	selEnd       int
	hasSelection bool
	rev          uint64
	clauses      []platform.PreeditClause
}

func imeCaretAnchorView(state *TextFieldState, comp imeCompView) (int, text.Affinity) {
	if state == nil {
		return 0, text.AffinityStrong
	}
	if comp.active {
		return state.sel.Range().Start + comp.selEnd, text.AffinityStrong
	}
	return state.sel.Focus, state.affinity
}

func (p *framePipeline) activeIMEView(n *RenderNode) imeCompView {
	if p == nil || p.tree == nil || n == nil {
		return imeCompView{}
	}
	if p.verifyOnly {
		v := &p.tree.verifyIME
		if !v.active || v.nodeID != n.id || n.flags&flagHasFocus == 0 {
			return imeCompView{}
		}
		if !canAcceptIME(p.tree, n) || n.cold.editable.state != v.statePtr || n.cold.editable.effectiveMultiLine() != v.multiline {
			return imeCompView{}
		}
		return imeCompView{
			active:       true,
			text:         v.text,
			selStart:     v.selStart,
			selEnd:       v.selEnd,
			hasSelection: v.hasSelection,
			rev:          v.rev,
			clauses:      v.clauses,
		}
	}
	if p.win == nil {
		return imeCompView{}
	}
	comp := p.win.activeIMEForNode(p.tree, n)
	if comp == nil {
		return imeCompView{}
	}
	return imeCompView{
		active:       true,
		text:         comp.text,
		selStart:     comp.selStart,
		selEnd:       comp.selEnd,
		hasSelection: comp.hasSelection,
		rev:          comp.rev,
		clauses:      comp.clauses(),
	}
}

func (w *Window) activeIMEForNode(t *treeStore, n *RenderNode) *imeComposition {
	if w == nil || w.closed || t == nil || n == nil || !w.ime.comp.active {
		return nil
	}
	if w.ime.comp.nodeID != n.id || w.focus.nodeID != n.id || w.hasPendingFocusLeaving(n.id) {
		return nil
	}
	if !canAcceptIME(t, n) || n.cold.editable.state != w.ime.comp.statePtr {
		return nil
	}
	return &w.ime.comp
}

func (w *Window) activeIMESink() imeHostSink {
	if w == nil {
		return nil
	}
	if w.ime.host.sink != nil {
		return w.ime.host.sink
	}
	if w.plat != nil {
		return w.plat
	}
	return nil
}

func (w *Window) commitsCompositionOnBlur() bool {
	if w == nil {
		return true
	}
	if w.ime.host.commitOnBlurSet {
		return w.ime.host.commitOnBlur
	}
	if sink := w.activeIMESink(); sink != nil {
		_, ok := sink.(platform.CompositionController)
		return ok
	}
	return true
}

func (w *Window) setCommitCompositionOnBlur(v bool) {
	if w == nil || w.closed {
		return
	}
	w.ime.host.commitOnBlurSet = true
	w.ime.host.commitOnBlur = v
}

func (w *Window) markIMESyncDirty() {
	if w == nil || w.closed || w.activeIMESink() == nil {
		return
	}
	w.ime.sync.syncDirty = true
}

func (w *Window) setIMECaptureHook(sink imeHostSink) {
	if w == nil || w.closed {
		return
	}
	w.ime.host.sink = sink
	w.ime.sync.lastSynced = imeTextInputSync{}
	w.ime.sync.published = platform.TextInput{}
	w.ime.sync.syncDirty = w.activeIMESink() != nil
}

func (w *Window) effectiveHidden() bool {
	if w.ime.lifeDepth > 0 {
		return w.hidden || w.ime.desiredHidden
	}
	return w.hidden
}

func (w *Window) effectiveActive() bool {
	if w.ime.lifeDepth > 0 {
		return w.active && w.ime.desiredActive
	}
	return w.active
}

func (w *Window) isIMEBusyForOutbound() bool {
	if w == nil || w.pipeline == nil || w.app == nil {
		return true
	}
	return w.pipeline.producingFrame ||
		w.input.flush.phase == flushRunning ||
		w.input.dispatchDepth > 0 ||
		w.ime.sync.inPlatformSync ||
		w.app.batchDepth > 0 ||
		w.app.isVerifyReadOnly() ||
		!phaseAllowsImmediateFlush(w.app.effectivePhase())
}

func (w *Window) canAcceptControlledIMEInput() bool {
	if w == nil || w.closed || w.hidden || !w.active || w.pipeline == nil {
		return false
	}
	r := &w.input
	return r.isEngineIdleForInput() &&
		!r.hasPendingWork() &&
		!w.pipeline.lifecycle.hasPostEvents() &&
		!w.ime.sync.inPlatformSync
}

func (w *Window) canWriteIMEQueryCache() bool {
	if !w.isVisibleActive() {
		return false
	}
	p := w.pipeline
	return !p.producingFrame &&
		!p.verifyOnly &&
		!w.app.isVerifyReadOnly() &&
		w.app.batchDepth == 0 &&
		w.input.dispatchDepth == 0 &&
		!w.input.queue.draining &&
		!w.ime.sync.inPlatformSync &&
		!p.lifecycle.hasPostEvents() &&
		!p.lifecycle.drainingPostEvents &&
		w.input.flush.phase == flushIdle
}

func (w *Window) liveTreeForIME() *treeStore {
	if w == nil || w.closed || w.pipeline == nil {
		return nil
	}
	return w.pipeline.tree
}

func (w *Window) canDispatchNonComposingIME(t *treeStore) bool {
	return t != nil && !w.input.dispatchRevoked() && !w.ime.comp.active
}

func (w *Window) isStateFocusedEditable(s *TextFieldState) bool {
	t := w.liveTreeForIME()
	if t == nil || s == nil {
		return false
	}
	if w.focus.activeEdit.state == s {
		return true
	}
	if w.focus.nodeID.Valid() {
		fn := t.arena.resolve(w.focus.nodeID)
		if fn != nil && fn.flags&flagDead == 0 && fn.kind == kindEditableText && fn.cold != nil && fn.cold.editable != nil && fn.cold.editable.state == s {
			return true
		}
	}
	return false
}

func (w *Window) clearIMESession() {
	if w == nil {
		return
	}
	if w.ime.session.id != 0 {
		w.ime.session = imeSessionBinding{}
		w.ime.externalInvalidation++
		w.ime.queryCache.clear()
	}
}

func (w *Window) syncIMESessionForFocusedNode(t *treeStore, fn *RenderNode) uint64 {
	if w == nil || w.closed || !w.isVisibleActive() || !canPublishTextInput(t, fn) {
		w.clearIMESession()
		return 0
	}
	ec := fn.cold.editable
	state := ec.state
	sec := editableIsSecure(fn)
	multi := ec.effectiveMultiLine()
	cur := w.ime.session
	if cur.id != 0 && cur.nodeID == fn.id && cur.statePtr == state && cur.secure == sec && cur.multiline == multi {
		return cur.id
	}
	id := allocIMESession()
	w.ime.session = imeSessionBinding{
		id:        id,
		nodeID:    fn.id,
		statePtr:  state,
		secure:    sec,
		multiline: multi,
	}
	w.ime.externalInvalidation++
	w.ime.queryCache.clear()
	w.markIMESyncDirty()
	return id
}

func (w *Window) ensureIMESessionForFocused() {
	t := w.liveTreeForIME()
	if t == nil || !w.isVisibleActive() || !w.focus.nodeID.Valid() || w.hasPendingFocusLeaving(w.focus.nodeID) {
		return
	}
	w.syncIMESessionForFocusedNode(t, t.arena.resolve(w.focus.nodeID))
}

func (w *Window) rotateActiveIMESession() {
	if w == nil || w.closed {
		return
	}
	if !w.isVisibleActive() || w.ime.session.id == 0 {
		w.clearIMESession()
		return
	}
	w.ime.session.id = allocIMESession()
	w.ime.externalInvalidation++
	w.ime.queryCache.clear()
	w.markIMESyncDirty()
}

func (w *Window) invalidateIMEForNodeConfigChange(t *treeStore, nodeID NodeID) {
	if w == nil || w.closed {
		return
	}
	if w.ime.comp.active && w.ime.comp.nodeID == nodeID {
		w.discardCompositionInFrame(t)
	}
	if w.ime.session.nodeID == nodeID {
		w.clearIMESession()
	}
	w.markIMESyncDirty()
}

func (w *Window) noteIMEPendingChangeCause(cause platform.TextChangeCause) {
	if w == nil || w.closed || cause == platform.TextChangeNone {
		return
	}
	if cause == platform.TextChangeExternal || w.ime.sync.pendingCause == platform.TextChangeNone {
		w.ime.sync.pendingCause = cause
	}
}

func (w *Window) breakActiveCompositionExternal(t *treeStore, nodeID NodeID) {
	if w == nil || w.closed || !w.ime.comp.active || w.ime.comp.nodeID != nodeID {
		return
	}
	w.discardCompositionInFrame(t)
	w.rotateActiveIMESession()
	w.noteIMEPendingChangeCause(platform.TextChangeExternal)
	w.wakeIfNeedsNextFrame()
}

func (w *Window) recordEditableMutationOrigin(targetID NodeID, state *TextFieldState) {
	if w == nil || w.closed || !targetID.Valid() || targetID != w.focus.nodeID || !w.isStateFocusedEditable(state) {
		return
	}
	if w.ime.inIMEEdit {
		w.noteIMEPendingChangeCause(platform.TextChangeIME)
		return
	}
	w.ime.editSeq++
	w.noteIMEPendingChangeCause(platform.TextChangeExternal)
}

func (w *Window) withIMEEditOrigin(fn func()) {
	prev := w.ime.inIMEEdit
	w.ime.inIMEEdit = true
	defer func() { w.ime.inIMEEdit = prev }()
	fn()
}

// onProgrammaticMutation implements D4669 Q3, D4676 session invalidation, and
// M2.5-editor ResetDocument contract: safe no-op when unmounted; when breaking
// an active composition, discards it and rotates the authoritative IME session;
// non-composing programmatic mutations keep the same session and mark external
// change cause for the next sync.
func (s *TextFieldState) onProgrammaticMutation() {
	s.onProgrammaticMutationKind(true, true)
}

func (s *TextFieldState) onProgrammaticMutationKind(textMutated, selMutated bool) {
	if s == nil || s.ownerApp == nil {
		return
	}
	for _, w := range s.ownerApp.windows {
		if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil {
			continue
		}
		brokeComp := false
		if w.ime.comp.active && w.ime.comp.statePtr == s {
			w.discardCompositionInFrame(w.pipeline.tree)
			w.rotateActiveIMESession()
			brokeComp = true
		}
		if !brokeComp && !(textMutated || selMutated) {
			continue
		}
		if brokeComp || w.isStateFocusedEditable(s) {
			w.ime.editSeq++
			if textMutated {
				w.ime.externalInvalidation++
			}
			w.noteIMEPendingChangeCause(platform.TextChangeExternal)
			w.ime.queryCache.clear()
			w.markIMESyncDirty()
			w.wakeIfNeedsNextFrame()
		}
	}
}

func (w *Window) discardCompositionInFrame(t *treeStore) {
	if w == nil || !w.ime.comp.active {
		return
	}
	prevID := w.ime.comp.nodeID
	w.ime.comp.clear()
	w.ime.queryCache.clear()
	w.markIMESyncDirty()
	if t != nil {
		t.imeNeedsResolve = true
		if prevN := t.arena.resolve(prevID); prevN != nil && prevN.flags&flagDead == 0 {
			t.markDirty(prevN, dirtyPaint)
		}
	}
}

func clonePreeditEvent(ev platform.PreeditEvent) platform.PreeditEvent {
	if len(ev.Clauses) > 0 {
		ev.Clauses = slices.Clone(ev.Clauses)
	}
	return ev
}

func cloneIMECommitEvent(ev platform.IMECommitEvent) platform.IMECommitEvent {
	if ev.HasNextPreedit {
		ev.NextPreedit = clonePreeditEvent(ev.NextPreedit)
	}
	return ev
}

func cloneIMEBatchEditEvent(ev platform.IMEBatchEditEvent) platform.IMEBatchEditEvent {
	if len(ev.Ops) == 0 {
		return ev
	}
	ops := make([]platform.IMEBatchOp, len(ev.Ops))
	for i := range ev.Ops {
		op := ev.Ops[i]
		switch op.Kind {
		case platform.IMEBatchOpPreedit:
			op.Preedit = clonePreeditEvent(op.Preedit)
		case platform.IMEBatchOpCommit:
			op.Commit = cloneIMECommitEvent(op.Commit)
		case platform.IMEBatchOpSelect:
		}
		ops[i] = op
	}
	ev.Ops = ops
	return ev
}

func pendingIMENeedsEditSeq(in *pendingIMEInput) bool {
	if in == nil {
		return false
	}
	switch in.op {
	case imeOpPreedit:
		return in.preedit.HasReplaceRange
	case imeOpCommit:
		return in.commit.HasReplaceRange || (in.commit.HasNextPreedit && in.commit.NextPreedit.HasReplaceRange)
	case imeOpSelect, imeOpReplaceText, imeOpSelectText:
		return true
	case imeOpBatchEdit:
		return batchEditNeedsEditSeq(in.batch)
	default:
		return false
	}
}

func batchEditNeedsEditSeq(ev platform.IMEBatchEditEvent) bool {
	for i := range ev.Ops {
		op := &ev.Ops[i]
		switch op.Kind {
		case platform.IMEBatchOpSelect:
			return true
		case platform.IMEBatchOpPreedit:
			if op.Preedit.HasReplaceRange {
				return true
			}
		case platform.IMEBatchOpCommit:
			if op.Commit.HasReplaceRange || (op.Commit.HasNextPreedit && op.Commit.NextPreedit.HasReplaceRange) {
				return true
			}
		}
	}
	return false
}

func (w *Window) captureIMEInputIdentity(op imeInputOp, session uint64, commitEv platform.IMECommitEvent) (targetID NodeID, statePtr *TextFieldState, focusSeq, extSeq, editSeq uint64, ok bool) {
	t := w.input.tree()
	if t == nil || session == 0 || session != w.ime.session.id {
		return 0, nil, 0, 0, 0, false
	}
	fn := t.arena.resolve(w.focus.nodeID)
	if !canPublishTextInput(t, fn) {
		return 0, nil, 0, 0, 0, false
	}
	if editableIsSecure(fn) {
		if op != imeOpCommit || !isAllowedSecureIMECommit(commitEv) {
			return 0, nil, 0, 0, 0, false
		}
	}
	return fn.id, fn.cold.editable.state, w.focus.pendingSeq, w.ime.externalInvalidation, w.ime.editSeq, true
}

func (w *Window) enqueuePendingIMEInput(in pendingIMEInput) {
	targetID, statePtr, focusSeq, extSeq, editSeq, ok := w.captureIMEInputIdentity(in.op, in.session, in.commit)
	if !ok {
		return
	}
	in.targetNodeID = targetID
	in.statePtr = statePtr
	in.focusSeq = focusSeq
	in.extSeq = extSeq
	in.editSeq = editSeq
	w.input.enqueuePendingInput(pendingInput{
		kind: inputKindIME,
		ime:  &in,
	})
}

func (w *Window) matchesPendingIMEIdentity(in *pendingIMEInput) bool {
	if in == nil || !w.isVisibleActive() {
		return false
	}
	t := w.input.tree()
	if t == nil {
		return false
	}
	if w.focus.nodeID != in.targetNodeID ||
		w.focus.pendingSeq != in.focusSeq ||
		in.session == 0 ||
		in.session != w.ime.session.id ||
		in.extSeq != w.ime.externalInvalidation {
		return false
	}
	if pendingIMENeedsEditSeq(in) && in.editSeq != w.ime.editSeq {
		return false
	}
	fn := t.arena.resolve(w.focus.nodeID)
	if !canPublishTextInput(t, fn) || fn.cold.editable.state != in.statePtr {
		return false
	}
	if editableIsSecure(fn) {
		return in.op == imeOpCommit && isAllowedSecureIMECommit(in.commit)
	}
	return true
}

func (w *Window) dispatchPendingIMEInput(in *pendingIMEInput) (deferred bool) {
	if !w.matchesPendingIMEIdentity(in) {
		return false
	}
	if w.pipeline.lifecycle.hasPostEvents() {
		w.input.pushFrontPendingInput(pendingInput{kind: inputKindIME, ime: in})
		return true
	}
	w.runControlledIMEInput(func() {
		switch in.op {
		case imeOpPreedit:
			w.dispatchPreeditEvent(in.preedit)
		case imeOpCommit:
			w.dispatchIMECommitEvent(in.commit)
		case imeOpSelect:
			w.dispatchIMESelectEvent(in.sel)
		case imeOpBatchEdit:
			w.dispatchIMEBatchEditEvent(in.batch)
		case imeOpReplaceText:
			w.dispatchReplaceTextEvent(in.start, in.end, in.text)
		case imeOpSelectText:
			w.dispatchSelectTextEvent(in.start, in.end)
		}
	})
	return false
}

func (w *Window) runControlledIMEInput(fn func()) {
	r := &w.input
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	r.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	completed := false
	defer func() {
		w.finishInputDispatch(completed)
	}()
	fn()
	completed = true
}

func (w *Window) isInExitCommitScope(session uint64) bool {
	return session != 0 &&
		w.ime.exitCommitSession == session &&
		!w.hidden &&
		w.active
}

func (w *Window) sendPreedit(preeditText string, caret int) {
	w.sendPreeditWithClauses(preeditText, caret, caret, nil)
}

func (w *Window) sendPreeditWithClauses(preeditText string, selStart, selEnd int, clauses []platform.PreeditClause) {
	if w == nil || w.closed {
		return
	}
	w.sendPreeditEvent(platform.PreeditEvent{
		Session:      w.ime.session.id,
		Text:         preeditText,
		SelStart:     selStart,
		SelEnd:       selEnd,
		HasSelection: true,
		Clauses:      clauses,
	})
}

func (w *Window) sendPreeditEvent(ev platform.PreeditEvent) {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.sendPreedit")
	if ev.Session == 0 {
		return
	}
	if w.ime.sync.inPlatformSync && ev.Text == "" {
		return
	}
	inExitCommit := w.isInExitCommitScope(ev.Session)
	if !inExitCommit && (ev.Session != w.ime.session.id || !w.isVisibleActive()) {
		return
	}
	if inExitCommit {
		if w.canAcceptControlledIMEInput() {
			w.runControlledIMEInput(func() {
				w.dispatchPreeditEvent(ev)
			})
		}
		return
	}
	if !w.input.canAcceptSyncInput() {
		w.enqueuePendingIMEInput(pendingIMEInput{
			op:      imeOpPreedit,
			session: ev.Session,
			preedit: clonePreeditEvent(ev),
		})
		return
	}
	w.runControlledIMEInput(func() {
		w.dispatchPreeditEvent(ev)
	})
	w.drainPendingInputsAtSafeExit()
}

func (w *Window) sendIMECommit(ev platform.IMECommitEvent) {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.sendIMECommit")
	if !platform.ValidateIMECommitEvent(ev) {
		return
	}
	inExitCommit := w.isInExitCommitScope(ev.Session)
	if !inExitCommit && (ev.Session != w.ime.session.id || !w.isVisibleActive()) {
		return
	}
	if inExitCommit {
		if w.canAcceptControlledIMEInput() {
			w.runControlledIMEInput(func() {
				w.dispatchIMECommitEvent(ev)
			})
		}
		return
	}
	if !w.input.canAcceptSyncInput() {
		w.enqueuePendingIMEInput(pendingIMEInput{
			op:      imeOpCommit,
			session: ev.Session,
			commit:  cloneIMECommitEvent(ev),
		})
		return
	}
	w.runControlledIMEInput(func() {
		w.dispatchIMECommitEvent(ev)
	})
	w.drainPendingInputsAtSafeExit()
}

func (w *Window) sendIMESelect(ev platform.IMESelectEvent) {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.sendIMESelect")
	if !w.isVisibleActive() || !platform.ValidateIMESelectEvent(ev, w.ime.session.id) {
		return
	}
	if !w.input.canAcceptSyncInput() {
		w.enqueuePendingIMEInput(pendingIMEInput{
			op:      imeOpSelect,
			session: ev.Session,
			sel:     ev,
		})
		return
	}
	w.runControlledIMEInput(func() {
		w.dispatchIMESelectEvent(ev)
	})
	w.drainPendingInputsAtSafeExit()
}

func (w *Window) sendIMEBatchEdit(ev platform.IMEBatchEditEvent) {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.sendIMEBatchEdit")
	if !w.isVisibleActive() || !platform.ValidateIMEBatchEditEvent(ev, w.ime.session.id) {
		return
	}
	if !w.input.canAcceptSyncInput() {
		w.enqueuePendingIMEInput(pendingIMEInput{
			op:      imeOpBatchEdit,
			session: ev.Session,
			batch:   cloneIMEBatchEditEvent(ev),
		})
		return
	}
	w.runControlledIMEInput(func() {
		w.dispatchIMEBatchEditEvent(ev)
	})
	w.drainPendingInputsAtSafeExit()
}

func (w *Window) sendReplaceText(start, end int, replacement string) {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.sendReplaceText")
	if !w.isVisibleActive() {
		return
	}
	if !w.input.canAcceptSyncInput() {
		w.enqueuePendingIMEInput(pendingIMEInput{
			op:      imeOpReplaceText,
			session: w.ime.session.id,
			start:   start,
			end:     end,
			text:    replacement,
		})
		return
	}
	w.runControlledIMEInput(func() {
		w.dispatchReplaceTextEvent(start, end, replacement)
	})
	w.drainPendingInputsAtSafeExit()
}

func (w *Window) sendSelectText(start, end int) {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.sendSelectText")
	if !w.isVisibleActive() {
		return
	}
	if !w.input.canAcceptSyncInput() {
		w.enqueuePendingIMEInput(pendingIMEInput{
			op:      imeOpSelectText,
			session: w.ime.session.id,
			start:   start,
			end:     end,
		})
		return
	}
	w.runControlledIMEInput(func() {
		w.dispatchSelectTextEvent(start, end)
	})
	w.drainPendingInputsAtSafeExit()
}

// dispatchPreeditEvent updates Window.ime.comp for an active IME session and
// explicitly tracks the wasActive -> nowActive transition edge (M2.5-editor seam symbol).
func (w *Window) dispatchPreeditEvent(ev platform.PreeditEvent) {
	_ = w.dispatchPreeditEventStep(ev)
}

func (w *Window) dispatchPreeditEventStep(ev platform.PreeditEvent) bool {
	r := &w.input
	t := r.tree()
	if t == nil || r.dispatchRevoked() || ev.Session == 0 || ev.Session != w.ime.session.id {
		return false
	}
	r.clearEditableClickRecord()
	if !utf8.ValidString(ev.Text) {
		w.reportWindowError(errInvalidUTF8Text)
		return false
	}
	wasActive := w.ime.comp.active
	if ev.Text == "" {
		if wasActive {
			w.discardCompositionInFrame(t)
			w.wakeIfNeedsNextFrame()
		}
		return true
	}
	fn := t.arena.resolve(w.focus.nodeID)
	if !canAcceptIME(t, fn) {
		if wasActive {
			w.discardCompositionInFrame(t)
			w.wakeIfNeedsNextFrame()
		}
		return false
	}
	if w.hasPendingFocusLeaving(fn.id) {
		// Preserve existing w.ime.comp while focus is leaving so migrateActiveEditSession
		// settles it according to blur policy instead of dropping text.
		return false
	}
	state := fn.cold.editable.state
	if r.editable.drag.active {
		r.stopEditableDrag()
	}
	if !wasActive && ev.HasReplaceRange {
		if !w.applyPreeditInitialReplaceRange(t, fn, state, ev) {
			return false
		}
		fn = t.arena.resolve(w.focus.nodeID)
		if !canAcceptIME(t, fn) || fn.cold.editable.state != state || w.hasPendingFocusLeaving(fn.id) {
			return false
		}
	}
	s0, s1 := resolvePreeditSelection(ev)
	sameSession := wasActive && w.ime.comp.nodeID == fn.id && w.ime.comp.statePtr == state
	if wasActive && !sameSession {
		if prevN := t.arena.resolve(w.ime.comp.nodeID); prevN != nil && prevN.flags&flagDead == 0 {
			t.markDirty(prevN, dirtyPaint)
		}
	}
	if !sameSession {
		state.breakUndoCoalescing()
		w.bumpActiveEditPasteEpoch()
	}
	w.ime.comp.active = true
	w.ime.comp.nodeID = fn.id
	w.ime.comp.statePtr = state
	w.ime.comp.text = ev.Text
	w.ime.comp.selStart = s0
	w.ime.comp.selEnd = s1
	w.ime.comp.hasSelection = ev.HasSelection
	w.ime.comp.rev++
	w.ime.comp.setClauses(ev.Clauses, ev.Text)
	nowActive := w.ime.comp.active
	_ = nowActive
	w.ime.queryCache.clear()
	t.imeNeedsResolve = true
	t.markDirty(fn, dirtyPaint)
	w.markIMESyncDirty()
	w.wakeIfNeedsNextFrame()
	return true
}

func resolvePreeditSelection(ev platform.PreeditEvent) (int, int) {
	if !ev.HasSelection {
		n := len(ev.Text)
		return n, n
	}
	s0 := alignOffsetToRuneStart(ev.Text, ev.SelStart)
	s1 := alignOffsetToRuneStart(ev.Text, ev.SelEnd)
	if s0 > s1 {
		return s1, s0
	}
	return s0, s1
}

func (w *Window) applyPreeditInitialReplaceRange(t *treeStore, fn *RenderNode, state *TextFieldState, ev platform.PreeditEvent) bool {
	docLen := len(state.text)
	rs := alignOffsetToRuneStart(state.text, min(max(ev.ReplaceStart, 0), docLen))
	re := alignOffsetToRuneEnd(state.text, min(max(ev.ReplaceEnd, 0), docLen))
	if rs > re {
		rs, re = re, rs
	}
	nextSel := snapSelectionToGraphemes(state.text, TextSelection{Anchor: rs, Focus: re})
	w.withIMEEditOrigin(func() {
		w.applyEditableSelectionMode(t, fn.id, nextSel, text.AffinityStrong, false, 0, false)
	})
	return !w.closed && !w.input.dispatchRevoked() && ev.Session == w.ime.session.id
}

func (w *Window) dispatchIMECommitEvent(ev platform.IMECommitEvent) bool {
	r := &w.input
	t := r.tree()
	if t == nil || r.dispatchRevoked() || !platform.ValidateIMECommitEvent(ev) || ev.Session != w.ime.session.id {
		return false
	}
	if ev.DeleteBefore < 0 || ev.DeleteAfter < 0 {
		return false
	}
	r.clearEditableClickRecord()
	if !utf8.ValidString(ev.Text) || (ev.HasNextPreedit && !utf8.ValidString(ev.NextPreedit.Text)) {
		w.reportWindowError(errInvalidUTF8Text)
		return false
	}
	fn := t.arena.resolve(w.focus.nodeID)
	if !canPublishTextInput(t, fn) {
		if w.ime.comp.active {
			w.discardCompositionInFrame(t)
			w.wakeIfNeedsNextFrame()
		}
		return false
	}
	if editableIsSecure(fn) && !isAllowedSecureIMECommit(ev) {
		return false
	}
	state := fn.cold.editable.state
	hadComp := w.ime.comp.active && w.ime.comp.nodeID == fn.id && w.ime.comp.statePtr == state
	rng, merge, ok := w.resolveIMECommitRange(state, ev, hadComp)
	if !ok {
		return false
	}
	if w.ime.comp.active {
		w.discardCompositionInFrame(t)
	}
	if rng.Start != rng.End || ev.Text != "" {
		w.withIMEEditOrigin(func() {
			w.applyEditableEdit(t, fn.id, rng, ev.Text, merge)
		})
	}
	w.ime.queryCache.clear()
	w.markIMESyncDirty()
	w.wakeIfNeedsNextFrame()
	if ev.HasNextPreedit {
		return w.dispatchPreeditEventStep(ev.NextPreedit)
	}
	return true
}

func (w *Window) resolveIMECommitRange(state *TextFieldState, ev platform.IMECommitEvent, hadComp bool) (TextRange, editMergeKind, bool) {
	if ev.HasReplaceRange {
		rng := TextRange{Start: ev.ReplaceStart, End: ev.ReplaceEnd}
		if err := validateTextRange(state.text, rng); err != nil {
			w.reportWindowError(err)
			return TextRange{}, editMergeNone, false
		}
		return rng, editMergeNone, true
	}
	if ev.DeleteBefore > 0 || ev.DeleteAfter > 0 {
		selRng := state.sel.Range()
		rawStart := 0
		if ev.DeleteBefore < selRng.Start {
			rawStart = selRng.Start - ev.DeleteBefore
		}
		docLen := len(state.text)
		rawEnd := docLen
		if ev.DeleteAfter < docLen-selRng.End {
			rawEnd = selRng.End + ev.DeleteAfter
		}
		delStart := alignOffsetToRuneStart(state.text, rawStart)
		delEnd := alignOffsetToRuneEnd(state.text, rawEnd)
		return TextRange{Start: delStart, End: delEnd}, editMergeNone, true
	}
	merge := insertMergeKind(ev.Text)
	if ev.FromComposition || hadComp {
		merge = editMergeNone
	}
	return state.sel.Range(), merge, true
}

func (w *Window) dispatchIMESelectEvent(ev platform.IMESelectEvent) bool {
	if !platform.ValidateIMESelectEvent(ev, w.ime.session.id) {
		return false
	}
	return w.dispatchSelectTextEvent(ev.Start, ev.End)
}

func (w *Window) dispatchIMEBatchEditEvent(ev platform.IMEBatchEditEvent) {
	t := w.input.tree()
	if t == nil || w.input.dispatchRevoked() || !platform.ValidateIMEBatchEditEvent(ev, w.ime.session.id) {
		return
	}
	fn := t.arena.resolve(w.focus.nodeID)
	if !canAcceptIME(t, fn) || w.hasPendingFocusLeaving(fn.id) {
		return
	}
	if !w.prevalidateIMEBatchEdit(ev) {
		return
	}
	for i := range ev.Ops {
		if w.closed || w.input.dispatchRevoked() || ev.Session != w.ime.session.id {
			return
		}
		op := ev.Ops[i]
		var ok bool
		switch op.Kind {
		case platform.IMEBatchOpPreedit:
			ok = w.dispatchPreeditEventStep(op.Preedit)
		case platform.IMEBatchOpCommit:
			ok = w.dispatchIMECommitEvent(op.Commit)
		case platform.IMEBatchOpSelect:
			ok = w.dispatchIMESelectEvent(op.Select)
		}
		if !ok {
			return
		}
	}
}

// prevalidateIMEBatchEdit performs deterministic structural pre-validation across
// all steps without simulating dynamic document length or InputFilter expansion;
// dynamic runtime bounds errors halt at the offending step.
func (w *Window) prevalidateIMEBatchEdit(ev platform.IMEBatchEditEvent) bool {
	for i := range ev.Ops {
		op := &ev.Ops[i]
		switch op.Kind {
		case platform.IMEBatchOpPreedit:
			if !utf8.ValidString(op.Preedit.Text) {
				w.reportWindowError(errInvalidUTF8Text)
				return false
			}
			if op.Preedit.HasReplaceRange && (op.Preedit.ReplaceStart < 0 || op.Preedit.ReplaceEnd < op.Preedit.ReplaceStart) {
				return false
			}
		case platform.IMEBatchOpCommit:
			if op.Commit.DeleteBefore < 0 || op.Commit.DeleteAfter < 0 {
				return false
			}
			if op.Commit.HasReplaceRange && (op.Commit.ReplaceStart < 0 || op.Commit.ReplaceEnd < op.Commit.ReplaceStart) {
				return false
			}
			if op.Commit.HasNextPreedit && op.Commit.NextPreedit.HasReplaceRange &&
				(op.Commit.NextPreedit.ReplaceStart < 0 || op.Commit.NextPreedit.ReplaceEnd < op.Commit.NextPreedit.ReplaceStart) {
				return false
			}
			if !utf8.ValidString(op.Commit.Text) || (op.Commit.HasNextPreedit && !utf8.ValidString(op.Commit.NextPreedit.Text)) {
				w.reportWindowError(errInvalidUTF8Text)
				return false
			}
		case platform.IMEBatchOpSelect:
			if op.Select.Start < 0 || op.Select.End < 0 {
				return false
			}
		}
	}
	return true
}

func (w *Window) dispatchReplaceTextEvent(start, end int, replacement string) {
	r := &w.input
	t := r.tree()
	if !w.canDispatchNonComposingIME(t) {
		return
	}
	r.clearEditableClickRecord()
	if !utf8.ValidString(replacement) {
		w.reportWindowError(errInvalidUTF8Text)
		return
	}
	fn := t.arena.resolve(w.focus.nodeID)
	if !canAcceptIME(t, fn) || w.hasPendingFocusLeaving(fn.id) {
		return
	}
	state := fn.cold.editable.state
	rng := TextRange{Start: start, End: end}
	if err := validateTextRange(state.text, rng); err != nil {
		w.reportWindowError(err)
		return
	}
	w.withIMEEditOrigin(func() {
		w.applyEditableEdit(t, fn.id, rng, replacement, editMergeNone)
	})
	w.ime.queryCache.clear()
	w.markIMESyncDirty()
}

func (w *Window) dispatchSelectTextEvent(start, end int) bool {
	r := &w.input
	t := r.tree()
	if !w.canDispatchNonComposingIME(t) {
		return false
	}
	r.clearEditableClickRecord()
	fn := t.arena.resolve(w.focus.nodeID)
	if fn == nil || fn.kind != kindEditableText || !canReceiveFocus(t, fn) || editablePrivacyBlocked(fn) || editableIsSecure(fn) || w.hasPendingFocusLeaving(fn.id) {
		return false
	}
	ec := fn.cold.editable
	if ec == nil || ec.state == nil {
		return false
	}
	state := ec.state
	if err := validateTextOffset(state.text, start); err != nil {
		w.reportWindowError(err)
		return false
	}
	if err := validateTextOffset(state.text, end); err != nil {
		w.reportWindowError(err)
		return false
	}
	nextSel := snapSelectionToGraphemes(state.text, TextSelection{Anchor: start, Focus: end})
	w.withIMEEditOrigin(func() {
		w.applyEditableSelection(t, fn.id, nextSel, text.AffinityStrong)
	})
	w.ime.queryCache.clear()
	w.markIMESyncDirty()
	return true
}

// finishComposition is the single composition terminator outside frame phases:
// clears Window.ime.comp and rotates the active IME session BEFORE invoking any
// user callback.
func (w *Window) finishComposition(mode compEndMode) {
	deferred := w.finishCompositionDeferSel(mode)
	if deferred.active {
		w.input.flushDeferredIMECommitSel(&deferred)
	}
}

func (w *Window) finishCompositionDeferSel(mode compEndMode) deferredIMECommitSel {
	if w == nil || w.closed || !w.ime.comp.active || w.pipeline == nil {
		return deferredIMECommitSel{}
	}
	t := w.pipeline.tree
	compNodeID := w.ime.comp.nodeID
	compState := w.ime.comp.statePtr
	compText := w.ime.comp.text
	w.discardCompositionInFrame(t)
	w.rotateActiveIMESession()
	w.noteIMEPendingChangeCause(platform.TextChangeExternal)
	w.wakeIfNeedsNextFrame()

	shouldCommit := mode == compEndCommit || (mode == compEndByPolicy && w.commitsCompositionOnBlur())
	if !shouldCommit || compText == "" {
		return deferredIMECommitSel{}
	}
	return w.commitIMECompositionCore(t, compNodeID, compState, compText, nil, false, w.currentNow(), true)
}

func (r *inputRouter) flushDeferredIMECommitSel(d *deferredIMECommitSel) {
	if d == nil || !d.active {
		return
	}
	nodeID, state, oldSel, now := d.nodeID, d.state, d.oldSel, d.now
	d.active = false
	if r == nil || r.win == nil || r.win.closed || r.dispatchRevoked() {
		return
	}
	t := r.tree()
	if t == nil {
		return
	}
	tok := pushActiveUIApp(r.win.app)
	defer popActiveUIApp(tok)
	r.win.fireDirectSelectionCallback(t, nodeID, state, oldSel, now)
}

// commitIMECompositionDirect commits compText without relying on inputRouter
// commitGen guards, running InputFilter -> OnChange -> OnSelectionChange ->
// OnEditEnd(finalChanged) with liveness re-checks after every callback.
func (w *Window) commitIMECompositionDirect(
	tree *treeStore,
	targetID NodeID,
	expectedState *TextFieldState,
	compText string,
	onEditEnd func(cx *Cx, ev EditEndEvent),
	oldEditedSinceFocus bool,
	now time.Time,
) {
	_ = w.commitIMECompositionCore(tree, targetID, expectedState, compText, onEditEnd, oldEditedSinceFocus, now, false)
}

func (w *Window) commitIMECompositionCore(
	tree *treeStore,
	targetID NodeID,
	expectedState *TextFieldState,
	compText string,
	onEditEnd func(cx *Cx, ev EditEndEvent),
	oldEditedSinceFocus bool,
	now time.Time,
	deferSelectionCallback bool,
) deferredIMECommitSel {
	if w == nil || w.closed || tree == nil {
		return deferredIMECommitSel{}
	}
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)

	textChanged := false
	var deferred deferredIMECommitSel
	n := tree.arena.resolve(targetID)
	if canAcceptIMEForCommit(n, expectedState) && compText != "" {
		ec := n.cold.editable
		oldSel := expectedState.sel
		multi := ec.spec.LineLimits.isMulti()
		allowTab := multi || ec.spec.AcceptsTab
		tChanged, sChanged, accepted, err := expectedState.applyFilteredEdit(
			oldSel.Range(), compText, ec.spec.InputFilter, multi, allowTab, editMergeNone,
		)
		if err != nil {
			w.reportWindowError(err)
		} else if accepted {
			textChanged = tChanged
			if tChanged || sChanged {
				w.recordEditableMutationOrigin(targetID, expectedState)
				if ec.effectiveMultiLine() {
					w.enqueueRevealEditableCaret(targetID)
				}
				if tChanged && w.focus.activeEdit.nodeID == targetID && w.focus.activeEdit.state == expectedState {
					w.focus.activeEdit.editedSinceFocus = true
				}
				w.markIMESyncDirty()
			}
			if tChanged {
				w.fireDirectChangeCallback(tree, targetID, expectedState, now)
			}
			if sChanged && !w.closed {
				if deferSelectionCallback {
					deferred = deferredIMECommitSel{
						active: true,
						nodeID: targetID,
						state:  expectedState,
						oldSel: oldSel,
						now:    now,
					}
				} else {
					w.fireDirectSelectionCallback(tree, targetID, expectedState, oldSel, now)
				}
			}
		}
	}
	if onEditEnd == nil || w.closed {
		return deferred
	}
	n = tree.arena.resolve(targetID)
	if n == nil || n.flags&flagDead != 0 {
		return deferred
	}
	baseCx := tree.baseCx()
	baseCx.now = now
	cx := tree.buildNodeCx(n, baseCx)
	onEditEnd(cx, EditEndEvent{Changed: oldEditedSinceFocus || textChanged})
	return deferred
}

func (w *Window) fireDirectChangeCallback(tree *treeStore, targetID NodeID, state *TextFieldState, now time.Time) {
	n := tree.arena.resolve(targetID)
	if n == nil || n.flags&flagDead != 0 || n.kind != kindEditableText || n.cold == nil || n.cold.editable == nil || n.cold.editable.state != state {
		return
	}
	cb := n.cold.editable.spec.OnChange
	if cb == nil {
		return
	}
	baseCx := tree.baseCx()
	baseCx.now = now
	cx := tree.buildNodeCx(n, baseCx)
	cb(cx, state.text)
}

func (w *Window) fireDirectSelectionCallback(tree *treeStore, targetID NodeID, state *TextFieldState, oldSel TextSelection, now time.Time) {
	if w.closed {
		return
	}
	n := tree.arena.resolve(targetID)
	if n == nil || n.flags&flagDead != 0 || n.kind != kindEditableText || n.cold == nil || n.cold.editable == nil {
		return
	}
	if n.cold.editable.state != state || state.sel == oldSel || n.cold.editable.spec.OnSelectionChange == nil {
		return
	}
	baseCx := tree.baseCx()
	baseCx.now = now
	cx := tree.buildNodeCx(n, baseCx)
	n.cold.editable.spec.OnSelectionChange(cx, state.sel)
}

func (w *Window) restoreIMESessionIfNeeded() {
	if !w.closed && w.isVisibleActive() && w.hasEditableNodes() && w.ime.session.id == 0 {
		w.ensureIMESessionForFocused()
		w.markIMESyncDirty()
	}
}

func (w *Window) setDesiredVisibility(hidden bool) {
	if w == nil || w.closed {
		return
	}
	if w.ime.lifeDepth == 0 {
		if w.hidden == hidden {
			return
		}
		w.ime.desiredHidden = hidden
		w.ime.desiredActive = w.active
		w.convergeLifecycleState()
		return
	}
	w.ime.desiredHidden = hidden
}

func (w *Window) setDesiredActive(active bool) {
	if w == nil || w.closed {
		return
	}
	if w.ime.lifeDepth == 0 {
		if w.active == active {
			return
		}
		w.ime.desiredHidden = w.hidden
		w.ime.desiredActive = active
		w.convergeLifecycleState()
		return
	}
	w.ime.desiredActive = active
}

func (w *Window) convergeLifecycleState() {
	prevActive := w.active
	needFlushPost := false
	needSyncInactive := false
	func() {
		w.ime.lifeDepth++
		defer func() {
			w.ime.lifeDepth--
		}()
		for range maxIMELifecycleConvergeItr {
			if w.closed {
				return
			}
			switch {
			case !w.hidden && w.ime.desiredHidden:
				if flushed, synced := w.applyHideTransition(); flushed {
					needFlushPost = true
					needSyncInactive = synced
				} else if synced {
					needSyncInactive = true
				}
			case w.hidden && !w.ime.desiredHidden:
				w.applyShowTransition()
				needSyncInactive = false
			case w.active && !w.ime.desiredActive:
				if w.applyDeactivateTransition() {
					needFlushPost = true
					needSyncInactive = true
				}
			case !w.active && w.ime.desiredActive:
				w.applyActivateTransition()
				needSyncInactive = false
			default:
				return
			}
		}
	}()
	if w.closed {
		return
	}
	w.restoreIMESessionIfNeeded()
	hasDeferred := (w.pipeline != nil && w.pipeline.lifecycle.hasPostEvents()) || w.input.canDrainPendingInputs()
	if needFlushPost || hasDeferred {
		w.flushPostAndPendingAtSafeExit()
	}
	if w.closed {
		return
	}
	w.restoreIMESessionIfNeeded()
	if needSyncInactive && !w.isVisibleActive() {
		w.syncIMEOnInactiveExit()
	}
	if !w.closed && w.active != prevActive {
		w.notifyOnActiveChange(w.active)
	}
}

func (w *Window) settleIMEForExit(stillWanted func() bool) bool {
	w.ime.queryCache.clear()
	if !w.ime.comp.active {
		return !w.closed && stillWanted()
	}
	if w.isIMEBusyForOutbound() || !w.canAcceptControlledIMEInput() {
		w.discardCompositionInFrame(w.pipeline.tree)
		return !w.closed && stillWanted()
	}
	if !w.commitsCompositionOnBlur() {
		w.finishComposition(compEndDiscard)
		return !w.closed && stillWanted()
	}
	if sink := w.activeIMESink(); sink != nil {
		if ctrl, ok := sink.(platform.CompositionController); ok && w.ime.session.id != 0 {
			sess := w.ime.session.id
			w.ime.exitCommitSession = sess
			func() {
				defer func() {
					w.ime.exitCommitSession = 0
				}()
				ctrl.CommitComposition(sess)
			}()
			if w.closed || !stillWanted() {
				return false
			}
		}
	}
	if w.ime.comp.active {
		w.finishComposition(compEndCommit)
	}
	return !w.closed && stillWanted()
}

func (w *Window) syncIMEOnInactiveExit() {
	if w.closed {
		return
	}
	if !w.isIMEBusyForOutbound() {
		w.syncIMEAfterCommit()
		return
	}
	if w.ime.sync.lastSynced.active {
		w.markIMESyncDirty()
		w.wakeIfPendingDeferredWork()
	}
}

func (w *Window) closeIMEStateMemoryOnly() (sink imeHostSink, shouldClear bool) {
	if w == nil {
		return nil, false
	}
	w.ime.comp.clear()
	w.ime.session = imeSessionBinding{}
	w.ime.exitCommitSession = 0
	w.ime.queryCache.clear()
	sink = w.activeIMESink()
	wasActive := w.ime.sync.lastSynced.active
	inSync := w.ime.sync.inPlatformSync
	w.ime.sync = imeSyncState{}
	w.ime.host.sink = nil
	if wasActive && !inSync && sink != nil {
		return sink, true
	}
	return nil, false
}

func (p *framePipeline) commitIMEFrameState(skipPaint bool) {
	if p == nil || p.verifyOnly || p.tree == nil {
		return
	}
	if !skipPaint {
		p.tree.imeNeedsResolve = false
	}
	if p.win != nil {
		p.win.ime.queryCache.clear()
		if skipPaint && (p.tree.editableNodeCount > 0 || p.win.ime.sync.lastSynced.active) {
			p.win.markIMESyncDirty()
		}
	}
}

func (w *Window) syncIMEAfterCommit() {
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil || w.app == nil {
		return
	}
	if w.app.isVerifyReadOnly() || w.app.batchDepth > 0 || w.pipeline.producingFrame || w.ime.sync.inPlatformSync {
		return
	}
	s := &w.ime.sync
	if !w.isVisibleActive() {
		w.clearIMESession()
		w.clearPlatformTextInput()
		return
	}
	t := w.pipeline.tree
	next, nextTI := w.computeDesiredTextInput(t)
	if next == s.lastSynced {
		s.syncDirty = false
		s.pendingCause = platform.TextChangeNone
		return
	}
	nextTI.ChangeCause = w.computeIMEChangeCause(s.lastSynced, next, s.pendingCause)

	s.lastSynced = next
	s.published = nextTI
	s.syncDirty = false
	s.pendingCause = platform.TextChangeNone

	sink := w.activeIMESink()
	if sink == nil {
		return
	}
	s.inPlatformSync = true
	defer func() { s.inPlatformSync = false }()
	if !next.active {
		sink.SetTextInput(nil)
		return
	}
	sink.SetTextInput(&s.published)
}

func (w *Window) computeIMEChangeCause(prev, next imeTextInputSync, pendingCause platform.TextChangeCause) platform.TextChangeCause {
	if !next.active || next.secure {
		return platform.TextChangeNone
	}
	if !prev.active || prev.nodeID != next.nodeID || prev.statePtr != next.statePtr {
		return platform.TextChangeNone
	}
	docOrSelChanged := prev.textRev != next.textRev ||
		prev.selStart != next.selStart ||
		prev.selEnd != next.selEnd ||
		prev.selectionReversed != next.selectionReversed
	if !docOrSelChanged {
		return platform.TextChangeNone
	}
	if pendingCause != platform.TextChangeNone {
		return pendingCause
	}
	return platform.TextChangeExternal
}

func (w *Window) clearPlatformTextInput() {
	s := &w.ime.sync
	wasActive := s.lastSynced.active
	s.lastSynced = imeTextInputSync{}
	s.published = platform.TextInput{}
	s.syncDirty = false
	s.pendingCause = platform.TextChangeNone
	if !wasActive {
		return
	}
	sink := w.activeIMESink()
	if sink == nil {
		return
	}
	s.inPlatformSync = true
	defer func() { s.inPlatformSync = false }()
	sink.SetTextInput(nil)
}

func (w *Window) computeDesiredTextInput(t *treeStore) (imeTextInputSync, platform.TextInput) {
	if !w.focus.nodeID.Valid() || w.hasPendingFocusLeaving(w.focus.nodeID) {
		w.clearIMESession()
		return imeTextInputSync{}, platform.TextInput{}
	}
	fn := t.arena.resolve(w.focus.nodeID)
	if !canPublishTextInput(t, fn) {
		w.clearIMESession()
		return imeTextInputSync{}, platform.TextInput{}
	}
	winBounds, ok := nodeWindowBounds(t, fn)
	if !ok {
		w.clearIMESession()
		return imeTextInputSync{}, platform.TextInput{}
	}
	_, localContentRect, _ := editablePaddingAndContentRect(fn)
	dx := winBounds.X - fn.bounds.X
	dy := winBounds.Y - fn.bounds.Y
	fieldRect := Rect{
		X:      localContentRect.X + dx,
		Y:      localContentRect.Y + dy,
		Width:  localContentRect.Width,
		Height: localContentRect.Height,
	}
	ec := fn.cold.editable
	state := ec.state
	fieldID := imeFieldID(t, fn)
	secure := editableIsSecure(fn)
	multi := ec.effectiveMultiLine()
	session := w.syncIMESessionForFocusedNode(t, fn)
	selecting := w.input.editable.drag.active && w.input.editable.drag.targetID == fn.id && w.input.editable.drag.mode == editableSelectChar

	if secure {
		sync := imeTextInputSync{
			active:    true,
			session:   session,
			nodeID:    fn.id,
			statePtr:  state,
			fieldID:   fieldID,
			x:         fieldRect.X,
			y:         fieldRect.Y,
			w:         fieldRect.Width,
			h:         fieldRect.Height,
			multiline: false,
			secure:    true,
			selecting: selecting,
		}
		ti := platform.TextInput{
			ID:        fieldID,
			X:         fieldRect.X,
			Y:         fieldRect.Y,
			W:         fieldRect.Width,
			H:         fieldRect.Height,
			Secure:    true,
			Selecting: selecting,
			Session:   session,
		}
		return sync, ti
	}

	rng := state.sel.Range()
	reversed := state.sel.Anchor > state.sel.Focus
	caretX, caretY, caretH := w.computeTextInputCaret(t, fn, fieldRect)
	sync := imeTextInputSync{
		active:            true,
		session:           session,
		nodeID:            fn.id,
		statePtr:          state,
		fieldID:           fieldID,
		x:                 fieldRect.X,
		y:                 fieldRect.Y,
		w:                 fieldRect.Width,
		h:                 fieldRect.Height,
		caretX:            caretX,
		caretY:            caretY,
		caretH:            caretH,
		textRev:           state.textRev,
		textLen:           len(state.text),
		selStart:          rng.Start,
		selEnd:            rng.End,
		selectionReversed: reversed,
		multiline:         multi,
		secure:            false,
		selecting:         selecting,
	}
	ti := platform.TextInput{
		ID:        fieldID,
		X:         fieldRect.X,
		Y:         fieldRect.Y,
		W:         fieldRect.Width,
		H:         fieldRect.Height,
		Text:      state.text,
		CaretX:    caretX,
		CaretY:    caretY,
		CaretH:    caretH,
		Multiline: multi,
		Secure:    false,
		SelStart:  rng.Start,
		SelEnd:    rng.End,
		Selecting: selecting,
		Session:   session,
		TextRev:   state.textRev,
	}
	return sync, ti
}

func (w *Window) computeTextInputCaret(t *treeStore, fn *RenderNode, fieldRect Rect) (x, y, h float32) {
	if box, ok := w.computeCaretBoxNoWrite(t, fn, fieldRect); ok {
		return box.X, box.Y, box.Height
	}
	return 0, 0, 0
}

func (w *Window) imeTextInputFocused(id string) bool {
	if !w.isVisibleActive() {
		return false
	}
	if !w.focus.nodeID.Valid() || w.hasPendingFocusLeaving(w.focus.nodeID) {
		return false
	}
	t := w.pipeline.tree
	if t == nil {
		return false
	}
	fn := t.arena.resolve(w.focus.nodeID)
	if !canPublishTextInput(t, fn) {
		return false
	}
	return imeFieldID(t, fn) == id
}

func (w *Window) isLiveForExitCommitRead() bool {
	return w != nil &&
		!w.closed &&
		!w.hidden &&
		w.active &&
		w.app != nil &&
		w.pipeline != nil &&
		!w.app.isVerifyReadOnly() &&
		!w.isBlockedByModalFilePanel()
}

func (w *Window) liveIMEQueryNodeAllowExit(allowExit bool) (*treeStore, *RenderNode) {
	if allowExit {
		if !w.isLiveForExitCommitRead() {
			return nil, nil
		}
	} else if !w.isVisibleActive() {
		return nil, nil
	}
	t := w.liveTreeForIME()
	if t == nil {
		return nil, nil
	}
	if !w.focus.nodeID.Valid() || w.hasPendingFocusLeaving(w.focus.nodeID) {
		return nil, nil
	}
	fn := t.arena.resolve(w.focus.nodeID)
	if !canPublishTextInput(t, fn) {
		return nil, nil
	}
	return t, fn
}

func (w *Window) liveIMEQueryNode() (*treeStore, *RenderNode) {
	return w.liveIMEQueryNodeAllowExit(false)
}

func (w *Window) liveIMEQueryNodeForSession(session uint64) (*treeStore, *RenderNode) {
	if session == 0 || w == nil || session != w.ime.session.id {
		return nil, nil
	}
	if w.isInExitCommitScope(session) {
		return w.liveIMEQueryNodeAllowExit(true)
	}
	return w.liveIMEQueryNodeAllowExit(false)
}

func (w *Window) imeTextStateFor(session uint64) (platform.TextState, bool) {
	empty := platform.TextState{MarkStart: -1, MarkEnd: -1}
	t, fn := w.liveIMEQueryNodeForSession(session)
	if fn == nil {
		return empty, false
	}
	return w.buildIMETextState(t, fn), true
}

func (w *Window) imeTextState() (platform.TextState, bool) {
	empty := platform.TextState{MarkStart: -1, MarkEnd: -1}
	t, fn := w.liveIMEQueryNode()
	if fn == nil {
		return empty, false
	}
	return w.buildIMETextState(t, fn), true
}

func (w *Window) buildIMETextState(t *treeStore, fn *RenderNode) platform.TextState {
	if editableIsSecure(fn) {
		return platform.TextState{MarkStart: -1, MarkEnd: -1}
	}
	state := fn.cold.editable.state
	rng := state.sel.Range()
	reversed := state.sel.Anchor > state.sel.Focus
	if comp := w.activeIMEForNode(t, fn); comp != nil {
		doc := composeIMEText(state.text, state.sel, comp.text)
		return platform.TextState{
			Text:              doc,
			SelStart:          rng.Start + comp.selStart,
			SelEnd:            rng.Start + comp.selEnd,
			MarkStart:         rng.Start,
			MarkEnd:           rng.Start + len(comp.text),
			SelectionReversed: reversed,
		}
	}
	return platform.TextState{
		Text:              state.text,
		SelStart:          rng.Start,
		SelEnd:            rng.End,
		MarkStart:         -1,
		MarkEnd:           -1,
		SelectionReversed: reversed,
	}
}

type imeQueryLayout struct {
	doc      string
	para     *text.Paragraph
	breakMap []lineBreakEntry
	blocks   *text.Blocks
	scrollX  float32
	multi    bool
	scale    float32
	rtl      bool
	env      textLayoutEnvSig
	comp     *imeComposition
}

func (w *Window) resolveIMEQueryLayout(t *treeStore, fn *RenderNode, localContentRect Rect, allowCacheWrite bool) (imeQueryLayout, bool) {
	ec := fn.cold.editable
	state := ec.state
	scale := normalizeScale(t.presentedScale)
	rtl := fn.effectiveLayoutDir() == LayoutDirectionRightToLeft
	multi := ec.effectiveMultiLine()
	comp := w.activeIMEForNode(t, fn)
	env := w.pipeline.textLayoutEnv(ec.textScaleFixed)

	maxWidthPx := float32(0)
	if multi {
		maxWidthPx = editableWrapWidthPx(localContentRect.Width, scale)
	}
	wantLayoutKey := ec.makeLayoutKey(scale, maxWidthPx, rtl, multi, env)

	if ql, ok := w.tryMainTreeIMELayout(ec, state, comp, wantLayoutKey, localContentRect, scale, rtl, multi, env); ok {
		return ql, true
	}

	preeditRev := uint64(0)
	if comp != nil {
		preeditRev = comp.rev
	}
	cacheKey := imeQueryCacheKey{
		nodeID:     fn.id,
		statePtr:   state,
		textRev:    state.textRev,
		sel:        state.sel,
		aff:        state.affinity,
		preeditRev: preeditRev,
		layoutKey:  wantLayoutKey,
		contentW:   localContentRect.Width,
		contentH:   localContentRect.Height,
		textAlign:  ec.textAlign,
	}
	if w.ime.queryCache.valid && w.ime.queryCache.key == cacheKey {
		return w.buildQueryLayoutFromCache(ec, state, comp, localContentRect, scale, rtl, multi, env), true
	}
	if allowCacheWrite && w.canWriteIMEQueryCache() && w.imeFonts() != nil {
		w.populateIMEQueryCache(ec, state, comp, cacheKey, maxWidthPx, scale, rtl, multi, env)
		if w.ime.queryCache.valid {
			return w.buildQueryLayoutFromCache(ec, state, comp, localContentRect, scale, rtl, multi, env), true
		}
	}
	return w.fallbackMainTreeIMELayout(ec, state, comp, scale, rtl, multi, env)
}

func (w *Window) imeFonts() *text.FontSystem {
	if w == nil || w.pipeline == nil {
		return nil
	}
	return w.pipeline.fonts
}

func (w *Window) tryMainTreeIMELayout(
	ec *editableCold,
	state *TextFieldState,
	comp *imeComposition,
	wantKey editableLayoutKey,
	localContentRect Rect,
	scale float32,
	rtl, multi bool,
	env textLayoutEnvSig,
) (imeQueryLayout, bool) {
	if comp != nil {
		return w.tryMainTreePreeditLayout(ec, state, comp, wantKey, scale, rtl, multi, env)
	}
	if ec.layoutTextRev != state.textRev || ec.layoutKey != wantKey {
		return imeQueryLayout{}, false
	}
	if multi {
		if ec.blocks == nil {
			return imeQueryLayout{}, false
		}
		return imeQueryLayout{
			doc:    state.text,
			blocks: ec.blocks,
			multi:  true,
			scale:  scale,
			rtl:    rtl,
			env:    env,
		}, true
	}
	if ec.para == nil {
		return imeQueryLayout{}, false
	}
	_ = localContentRect
	return imeQueryLayout{
		doc:      state.text,
		para:     ec.para,
		breakMap: ec.breakMap,
		scrollX:  ec.committedScrollX,
		multi:    false,
		scale:    scale,
		rtl:      rtl,
		env:      env,
	}, true
}

func (w *Window) tryMainTreePreeditLayout(
	ec *editableCold,
	state *TextFieldState,
	comp *imeComposition,
	wantKey editableLayoutKey,
	scale float32,
	rtl, multi bool,
	env textLayoutEnvSig,
) (imeQueryLayout, bool) {
	pe := ec.preedit
	if pe == nil || pe.baseRev != state.textRev || pe.baseSel != state.sel || pe.preeditRev != comp.rev || pe.layoutKey != wantKey {
		return imeQueryLayout{}, false
	}
	if multi {
		if pe.blocks == nil {
			return imeQueryLayout{}, false
		}
		return imeQueryLayout{
			doc:    pe.doc,
			blocks: pe.blocks,
			multi:  true,
			scale:  scale,
			rtl:    rtl,
			env:    env,
			comp:   comp,
		}, true
	}
	if pe.para == nil {
		return imeQueryLayout{}, false
	}
	return imeQueryLayout{
		doc:      pe.doc,
		para:     pe.para,
		breakMap: pe.breakMap,
		scrollX:  pe.committedScrollX,
		multi:    false,
		scale:    scale,
		rtl:      rtl,
		env:      env,
		comp:     comp,
	}, true
}

func (w *Window) buildQueryLayoutFromCache(
	ec *editableCold,
	state *TextFieldState,
	comp *imeComposition,
	localContentRect Rect,
	scale float32,
	rtl, multi bool,
	env textLayoutEnvSig,
) imeQueryLayout {
	qc := &w.ime.queryCache
	ql := imeQueryLayout{
		doc:      qc.doc,
		para:     qc.para,
		breakMap: qc.breakMap,
		blocks:   qc.blocks,
		multi:    multi,
		scale:    scale,
		rtl:      rtl,
		env:      env,
		comp:     comp,
	}
	if !multi && qc.para != nil && len(qc.para.Lines) > 0 {
		baseScrollX := ec.committedScrollX
		if comp != nil && ec.preedit != nil {
			baseScrollX = ec.preedit.committedScrollX
		}
		caretOff, caretAff := imeCaretAnchor(state, comp)
		projFocus := origToProjOffset(caretOff, qc.breakMap)
		_, ql.scrollX = computeSingleLineScrollX(
			&qc.para.Lines[0],
			projFocus,
			caretAff,
			baseScrollX,
			localContentRect,
			scale,
			ec.textAlign,
			w.effectiveActive(),
			false,
			ec.redacted,
		)
	}
	return ql
}

func (w *Window) populateIMEQueryCache(
	ec *editableCold,
	state *TextFieldState,
	comp *imeComposition,
	key imeQueryCacheKey,
	maxWidthPx, scale float32,
	rtl, multi bool,
	env textLayoutEnvSig,
) {
	fonts := w.imeFonts()
	if fonts == nil {
		return
	}
	doc := state.text
	if comp != nil {
		doc = composeIMEText(state.text, state.sel, comp.text)
	}
	st := ec.buildTextStyle(scale, rtl, env)
	if !multi {
		proj, bm := projectSingleLine(doc)
		opt := text.LayoutOptions{
			MaxWidth:            0,
			Wrap:                false,
			NoHangTrailingSpace: true,
			LineHeight:          ec.lineHeightPx(scale, env),
		}
		para := fonts.Layout(proj, st, opt)
		w.ime.queryCache = imeQueryCache{
			valid:    true,
			key:      key,
			doc:      doc,
			para:     para,
			breakMap: bm,
		}
		return
	}
	opt := text.LayoutOptions{
		MaxWidth:   maxWidthPx,
		Wrap:       true,
		LineHeight: ec.lineHeightPx(scale, env),
	}
	var blocks *text.Blocks
	if comp != nil && ec.blocks != nil && ec.layoutTextRev == state.textRev && ec.layoutKey == key.layoutKey {
		rng := state.sel.Range()
		blocks = ec.blocks.Clone()
		blocks.Update(doc, nil, rng.Start, rng.End, rng.Start+len(comp.text))
	} else {
		blocks = fonts.NewBlocks(doc, nil, st, opt)
	}
	w.ime.queryCache = imeQueryCache{
		valid:  true,
		key:    key,
		doc:    doc,
		blocks: blocks,
	}
}

func (w *Window) fallbackMainTreeIMELayout(
	ec *editableCold,
	state *TextFieldState,
	comp *imeComposition,
	scale float32,
	rtl, multi bool,
	env textLayoutEnvSig,
) (imeQueryLayout, bool) {
	if comp != nil {
		pe := ec.preedit
		if pe == nil || pe.baseRev != state.textRev || pe.baseSel != state.sel || pe.preeditRev != comp.rev {
			return imeQueryLayout{}, false
		}
		if multi {
			if pe.blocks == nil {
				return imeQueryLayout{}, false
			}
			return imeQueryLayout{
				doc:    pe.doc,
				blocks: pe.blocks,
				multi:  true,
				scale:  scale,
				rtl:    rtl,
				env:    env,
				comp:   comp,
			}, true
		}
		if pe.para == nil {
			return imeQueryLayout{}, false
		}
		return imeQueryLayout{
			doc:      pe.doc,
			para:     pe.para,
			breakMap: pe.breakMap,
			scrollX:  pe.committedScrollX,
			multi:    false,
			scale:    scale,
			rtl:      rtl,
			env:      env,
			comp:     comp,
		}, true
	}
	if ec.layoutTextRev != state.textRev {
		return imeQueryLayout{}, false
	}
	if multi {
		if ec.blocks == nil {
			return imeQueryLayout{}, false
		}
		return imeQueryLayout{
			doc:    state.text,
			blocks: ec.blocks,
			multi:  true,
			scale:  scale,
			rtl:    rtl,
			env:    env,
		}, true
	}
	if ec.para == nil {
		return imeQueryLayout{}, false
	}
	return imeQueryLayout{
		doc:      state.text,
		para:     ec.para,
		breakMap: ec.breakMap,
		scrollX:  ec.committedScrollX,
		multi:    false,
		scale:    scale,
		rtl:      rtl,
		env:      env,
	}, true
}

func (w *Window) computeCaretBoxNoWrite(t *treeStore, fn *RenderNode, fieldRect Rect) (Rect, bool) {
	localPadBox, localContentRect, pad := editablePaddingAndContentRect(fn)
	ql, ok := w.resolveIMEQueryLayout(t, fn, localContentRect, false)
	if !ok {
		return Rect{}, false
	}
	ec := fn.cold.editable
	caretOff, caretAff := imeCaretAnchor(ec.state, ql.comp)
	caretOff = min(max(caretOff, 0), len(ql.doc))
	winBounds, ok := nodeWindowBounds(t, fn)
	if !ok {
		return Rect{}, false
	}
	dy := winBounds.Y - fn.bounds.Y
	return w.caretRectForLayout(fn, ec, ql, fieldRect, localPadBox.Y+dy+pad[0], caretOff, caretAff)
}

func (w *Window) caretRectForLayout(
	fn *RenderNode,
	ec *editableCold,
	ql imeQueryLayout,
	winContentRect Rect,
	textBaseY float32,
	offset int,
	aff text.Affinity,
) (Rect, bool) {
	invScale := 1 / ql.scale
	if !ql.multi {
		if ql.para == nil || len(ql.para.Lines) == 0 {
			lineH := ec.logicalLineHeight(w.imeFonts(), ql.scale, ql.rtl, ql.env)
			x := emptyEditableCaretX(winContentRect, ec.textAlign, ec.placeholderPara, ql.rtl)
			return Rect{X: x, Y: winContentRect.Y, Width: 0, Height: lineH}, true
		}
		line := &ql.para.Lines[0]
		focused := fn.flags&flagHasFocus != 0 && w.effectiveActive()
		originX := singleLineOriginX(line, winContentRect, ql.scale, ec.textAlign, focused, ql.scrollX)
		projOff := origToProjOffset(offset, ql.breakMap)
		cx := originX + line.CaretXAffinity(projOff, aff)*invScale
		return Rect{X: cx, Y: winContentRect.Y + line.Top()*invScale, Width: 0, Height: line.Height * invScale}, true
	}
	if ql.blocks == nil {
		return Rect{}, false
	}
	var scrollY float32
	if sc := fn.scrollCold(); sc != nil {
		scrollY = sc.presentedScrollShift(ql.scale).Y
	}
	textOriginY := textBaseY - scrollY
	availW := max(winContentRect.Width, 0)
	k, li, virtual := ql.blocks.LineOf(offset, aff)
	topPx, hPx := ql.blocks.CaretLine(offset, aff)
	var cxPx float32
	if virtual {
		cxPx = alignedLineOffsetX(availW, 0, ec.textAlign, ql.blocks.EmptyRightToLeft()) * ql.scale
	} else {
		para, paraStart, _ := ql.blocks.Paragraph(k)
		l := &para.Lines[li]
		lineOff := alignedLineOffsetX(availW, l.Width*invScale, ec.textAlign, l.RightToLeft) * ql.scale
		cxPx = lineOff + l.CaretXAffinity(offset-paraStart, aff)
	}
	return Rect{
		X:      winContentRect.X + cxPx*invScale,
		Y:      textOriginY + topPx*invScale,
		Width:  0,
		Height: hPx * invScale,
	}, true
}

func (w *Window) imeAnchorRect() (Rect, bool) {
	t, fn := w.liveIMEQueryNode()
	if fn == nil {
		return Rect{}, false
	}
	winBounds, ok := nodeWindowBounds(t, fn)
	if !ok {
		return Rect{}, false
	}
	localPadBox, localContentRect, pad := editablePaddingAndContentRect(fn)
	dx := winBounds.X - fn.bounds.X
	dy := winBounds.Y - fn.bounds.Y
	winContentRect := Rect{
		X:      localContentRect.X + dx,
		Y:      localContentRect.Y + dy,
		Width:  localContentRect.Width,
		Height: localContentRect.Height,
	}
	if editableIsSecure(fn) {
		return winContentRect, true
	}
	ql, ok := w.resolveIMEQueryLayout(t, fn, localContentRect, true)
	if !ok {
		return winContentRect, true
	}
	ec := fn.cold.editable
	caretOff, caretAff := imeCaretAnchor(ec.state, ql.comp)
	caretOff = min(max(caretOff, 0), len(ql.doc))
	return w.caretRectForLayout(fn, ec, ql, winContentRect, localPadBox.Y+dy+pad[0], caretOff, caretAff)
}

func (w *Window) imeTextRectFor(session uint64, start, end int) (x, y, width, height float32, ok bool) {
	box, _, _, ok := w.imeTextRectRangeFor(session, start, end)
	if !ok {
		return 0, 0, 0, 0, false
	}
	return box.X, box.Y, box.W, box.H, true
}

func (w *Window) imeTextRectRangeFor(session uint64, start, end int) (box platform.Rect, first, last int, ok bool) {
	t, fn := w.liveIMEQueryNodeForSession(session)
	if fn == nil {
		return platform.Rect{}, 0, 0, false
	}
	return w.imeTextRectRangeNode(t, fn, start, end)
}

func (w *Window) imeTextRect(start, end int) (x, y, width, height float32, ok bool) {
	box, _, _, ok := w.imeTextRectRange(start, end)
	if !ok {
		return 0, 0, 0, 0, false
	}
	return box.X, box.Y, box.W, box.H, true
}

func (w *Window) imeTextRectRange(start, end int) (box platform.Rect, first, last int, ok bool) {
	t, fn := w.liveIMEQueryNode()
	if fn == nil {
		return platform.Rect{}, 0, 0, false
	}
	return w.imeTextRectRangeNode(t, fn, start, end)
}

func (w *Window) imeTextRectRangeNode(t *treeStore, fn *RenderNode, start, end int) (box platform.Rect, first, last int, ok bool) {
	if fn == nil || editableIsSecure(fn) {
		return platform.Rect{}, 0, 0, false
	}
	winBounds, ok := nodeWindowBounds(t, fn)
	if !ok {
		return platform.Rect{}, 0, 0, false
	}
	localPadBox, localContentRect, pad := editablePaddingAndContentRect(fn)
	dx := winBounds.X - fn.bounds.X
	dy := winBounds.Y - fn.bounds.Y
	winContentRect := Rect{
		X:      localContentRect.X + dx,
		Y:      localContentRect.Y + dy,
		Width:  localContentRect.Width,
		Height: localContentRect.Height,
	}
	ql, ok := w.resolveIMEQueryLayout(t, fn, localContentRect, true)
	if !ok {
		return platform.Rect{}, 0, 0, false
	}
	ec := fn.cold.editable
	docLen := len(ql.doc)
	s := alignOffsetToRuneStart(ql.doc, min(max(start, 0), docLen))
	e := alignOffsetToRuneStart(ql.doc, min(max(end, 0), docLen))
	if e < s {
		s, e = e, s
	}
	textBaseY := localPadBox.Y + dy + pad[0]
	if s == e {
		caretAff := text.AffinityStrong
		if caretOff, aff := imeCaretAnchor(ec.state, ql.comp); s == caretOff {
			caretAff = aff
		}
		r, rok := w.caretRectForLayout(fn, ec, ql, winContentRect, textBaseY, s, caretAff)
		if !rok {
			return platform.Rect{}, 0, 0, false
		}
		return platform.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height}, s, s, true
	}
	if !ql.multi {
		return w.singleLineTextRectRange(fn, ec, ql, winContentRect, s, e)
	}
	return w.multiLineTextRectRange(fn, ec, ql, winContentRect, textBaseY, s, e)
}

func (w *Window) singleLineTextRectRange(
	fn *RenderNode,
	ec *editableCold,
	ql imeQueryLayout,
	winContentRect Rect,
	s, e int,
) (platform.Rect, int, int, bool) {
	if ql.para == nil || len(ql.para.Lines) == 0 {
		return platform.Rect{}, 0, 0, false
	}
	line := &ql.para.Lines[0]
	invScale := 1 / ql.scale
	focused := fn.flags&flagHasFocus != 0 && w.effectiveActive()
	originX := singleLineOriginX(line, winContentRect, ql.scale, ec.textAlign, focused, ql.scrollX)
	ps := origToProjOffset(s, ql.breakMap)
	pe := origToProjOffset(e, ql.breakMap)
	if x0, x1, pFirst, pLast, ok := line.FirstVisualSpan(ps, pe); ok {
		first := projToOrigOffset(pFirst, ql.breakMap)
		last := projToOrigOffset(pLast, ql.breakMap)
		return platform.Rect{
			X: originX + x0*invScale,
			Y: winContentRect.Y + line.Top()*invScale,
			W: (x1 - x0) * invScale,
			H: line.Height * invScale,
		}, first, last, true
	}
	cx := originX + line.CaretXAffinity(ps, text.AffinityStrong)*invScale
	return platform.Rect{
		X: cx,
		Y: winContentRect.Y + line.Top()*invScale,
		W: 0,
		H: line.Height * invScale,
	}, s, e, true
}

func (w *Window) multiLineTextRectRange(
	fn *RenderNode,
	ec *editableCold,
	ql imeQueryLayout,
	winContentRect Rect,
	textBaseY float32,
	s, e int,
) (platform.Rect, int, int, bool) {
	if ql.blocks == nil {
		return platform.Rect{}, 0, 0, false
	}
	invScale := 1 / ql.scale
	var scrollY float32
	if sc := fn.scrollCold(); sc != nil {
		scrollY = sc.presentedScrollShift(ql.scale).Y
	}
	textOriginY := textBaseY - scrollY
	availW := max(winContentRect.Width, 0)
	k, li, virtual := ql.blocks.LineOf(s, text.AffinityStrong)
	if virtual {
		r, ok := w.caretRectForLayout(fn, ec, ql, winContentRect, textBaseY, s, text.AffinityStrong)
		if !ok {
			return platform.Rect{}, 0, 0, false
		}
		return platform.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height}, s, s, true
	}
	para, paraStart, _ := ql.blocks.Paragraph(k)
	l := &para.Lines[li]
	topPx, hPx := ql.blocks.CaretLine(s, text.AffinityStrong)
	lineOffPx := alignedLineOffsetX(availW, l.Width*invScale, ec.textAlign, l.RightToLeft) * ql.scale
	localStart := s - paraStart
	localEnd := min(e-paraStart, l.End)

	if localStart < l.End {
		if x0, x1, pFirst, pLast, ok := l.FirstVisualSpan(localStart, localEnd); ok {
			return platform.Rect{
				X: winContentRect.X + (lineOffPx+x0)*invScale,
				Y: textOriginY + topPx*invScale,
				W: (x1 - x0) * invScale,
				H: hPx * invScale,
			}, paraStart + pFirst, paraStart + pLast, true
		}
	}
	// s lies on a hard line break (or inside a single multi-byte grapheme at line end):
	// return a zero-width box at the line end and advance past the break so callers progress.
	nextBreakEnd := nextMultiLineBreakEnd(ql.blocks, k, li, para, paraStart, len(ql.doc))
	advEnd := min(e, max(s+1, nextBreakEnd))
	advEnd = alignOffsetToRuneStart(ql.doc, advEnd)
	if advEnd <= s && s < e {
		advEnd = e
	}
	cxPx := lineOffPx + l.CaretXAffinity(min(localStart, l.End), text.AffinityStrong)
	return platform.Rect{
		X: winContentRect.X + cxPx*invScale,
		Y: textOriginY + topPx*invScale,
		W: 0,
		H: hPx * invScale,
	}, s, advEnd, true
}

func nextMultiLineBreakEnd(blocks *text.Blocks, k, li int, para *text.Paragraph, paraStart, docLen int) int {
	if li+1 < len(para.Lines) {
		return paraStart + para.Lines[li+1].Start
	}
	if k+1 < blocks.Paragraphs() {
		_, nextStart, _ := blocks.Paragraph(k + 1)
		return nextStart
	}
	return docLen
}

func (w *Window) imeTextIndexAtFor(session uint64, x, y float32) int {
	t, fn := w.liveIMEQueryNodeForSession(session)
	if fn == nil {
		return -1
	}
	return w.imeTextIndexAtNode(t, fn, x, y)
}

func (w *Window) imeTextIndexAt(x, y float32) int {
	t, fn := w.liveIMEQueryNode()
	if fn == nil {
		return -1
	}
	return w.imeTextIndexAtNode(t, fn, x, y)
}

func (w *Window) imeTextIndexAtNode(t *treeStore, fn *RenderNode, x, y float32) int {
	if fn == nil || editableIsSecure(fn) {
		return -1
	}
	winBounds, ok := nodeWindowBounds(t, fn)
	if !ok {
		return -1
	}
	if !winBounds.Contains(Point{X: x, Y: y}) {
		return -1
	}
	localPadBox, localContentRect, pad := editablePaddingAndContentRect(fn)
	dx := winBounds.X - fn.bounds.X
	dy := winBounds.Y - fn.bounds.Y
	winContentRect := Rect{
		X:      localContentRect.X + dx,
		Y:      localContentRect.Y + dy,
		Width:  localContentRect.Width,
		Height: localContentRect.Height,
	}
	ql, ok := w.resolveIMEQueryLayout(t, fn, localContentRect, true)
	if !ok {
		return -1
	}
	ec := fn.cold.editable
	if ql.doc == "" {
		return 0
	}
	invScale := 1 / ql.scale
	if !ql.multi {
		if ql.para == nil || len(ql.para.Lines) == 0 {
			return -1
		}
		line := &ql.para.Lines[0]
		focused := fn.flags&flagHasFocus != 0 && w.effectiveActive()
		originX := singleLineOriginX(line, winContentRect, ql.scale, ec.textAlign, focused, ql.scrollX)
		projIdx, _ := line.IndexAtX((x - originX) * ql.scale)
		return projToOrigOffset(projIdx, ql.breakMap)
	}
	if ql.blocks == nil {
		return -1
	}
	var scrollY float32
	if sc := fn.scrollCold(); sc != nil {
		scrollY = sc.presentedScrollShift(ql.scale).Y
	}
	textOriginY := localPadBox.Y + dy + pad[0] - scrollY
	availW := max(winContentRect.Width, 0)
	localY := (y - textOriginY) * ql.scale
	k, li := ql.blocks.LineAtY(localY)
	if li < 0 {
		return 0
	}
	para, paraStart, _ := ql.blocks.Paragraph(k)
	if li >= len(para.Lines) {
		return len(ql.doc)
	}
	l := &para.Lines[li]
	lineOffPx := alignedLineOffsetX(availW, l.Width*invScale, ec.textAlign, l.RightToLeft) * ql.scale
	idx, _ := l.IndexAtX((x-winContentRect.X)*ql.scale - lineOffPx)
	return paraStart + idx
}

type bridgeIMESink struct {
	onSet func(*corebridge.IMETextInputDTO)
}

func (s *bridgeIMESink) SetTextInput(ti *platform.TextInput) {
	if s.onSet == nil {
		return
	}
	if ti == nil {
		s.onSet(nil)
		return
	}
	dto := corebridge.IMETextInputDTO{
		ID:          ti.ID,
		X:           ti.X,
		Y:           ti.Y,
		W:           ti.W,
		H:           ti.H,
		Text:        ti.Text,
		CaretX:      ti.CaretX,
		CaretY:      ti.CaretY,
		CaretH:      ti.CaretH,
		Multiline:   ti.Multiline,
		Secure:      ti.Secure,
		SelStart:    ti.SelStart,
		SelEnd:      ti.SelEnd,
		Selecting:   ti.Selecting,
		Session:     ti.Session,
		TextRev:     ti.TextRev,
		ChangeCause: uint8(ti.ChangeCause),
	}
	s.onSet(&dto)
}

type bridgeIMECommitSink struct {
	bridgeIMESink
	onCommit func(session uint64)
}

func (s *bridgeIMECommitSink) CommitComposition(session uint64) {
	if s.onCommit != nil {
		s.onCommit(session)
	}
}

var _ platform.CompositionController = (*bridgeIMECommitSink)(nil)

func (w *Window) imeStateDTO() (corebridge.IMEStateDTO, bool) {
	empty := corebridge.IMEStateDTO{MarkStart: -1, MarkEnd: -1}
	t, fn := w.liveIMEQueryNode()
	if fn == nil {
		return empty, false
	}
	fieldID := imeFieldID(t, fn)
	sess := w.ime.session.id
	if editableIsSecure(fn) {
		return corebridge.IMEStateDTO{
			Redacted:  true,
			Session:   sess,
			FieldID:   fieldID,
			MarkStart: -1,
			MarkEnd:   -1,
		}, true
	}
	st := w.buildIMETextState(t, fn)
	dto := corebridge.IMEStateDTO{
		Session:           sess,
		FieldID:           fieldID,
		DocumentText:      st.Text,
		SelectionStart:    st.SelStart,
		SelectionEnd:      st.SelEnd,
		MarkStart:         st.MarkStart,
		MarkEnd:           st.MarkEnd,
		SelectionReversed: st.SelectionReversed,
	}
	if comp := w.activeIMEForNode(t, fn); comp != nil {
		dto.Active = true
		dto.Preedit = comp.text
		if cls := comp.clauses(); len(cls) > 0 {
			dto.Clauses = make([]corebridge.IMEClauseDTO, len(cls))
			for i, cl := range cls {
				dto.Clauses[i] = corebridge.IMEClauseDTO{
					Start: cl.Start,
					End:   cl.End,
					Style: uint8(cl.Style),
				}
			}
		}
	}
	return dto, true
}
