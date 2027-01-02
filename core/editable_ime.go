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
	convergeDepth        int
	desiredHidden        bool
	desiredActive        bool
	nativeHidden         bool
	nativeVisUnknown     bool
	nativeVisDirty       bool
	pendingActivate      bool
	nativeVisInFlight    bool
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

// imeEventIdentity freezes the target one inbound IME event was admitted
// against. Queued replay and every follow-up step of a compound event compare
// it before touching the document again.
type imeEventIdentity struct {
	session  uint64
	targetID NodeID
	extSeq   uint64
	editSeq  uint64
}

type pendingIMEInput struct {
	op       imeInputOp
	session  uint64
	identity imeEventIdentity
	statePtr *TextFieldState
	focusSeq uint64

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

// editableDeclaredSecure reports whether the current frame declaration marks n
// as secure via either EditableTextSpec.Secure or Semantics.Secure(true).
func editableDeclaredSecure(n *RenderNode) bool {
	if n == nil || n.cold == nil {
		return false
	}
	if n.cold.editable != nil && n.cold.editable.spec.Secure {
		return true
	}
	return n.cold.semantics != nil && n.cold.semantics.spec.secure
}

// editableIsSecure reports the fail-closed protection identity of n (D4669 Q7).
// Strengthening takes effect immediately upon reconcile; weakening remains
// protected until the replacement frame commits.
func editableIsSecure(n *RenderNode) bool {
	if editableDeclaredSecure(n) {
		return true
	}
	return n != nil && n.cold != nil && n.cold.editable != nil && n.cold.editable.publishedSecure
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

// hasPendingFocusLeaving reports whether the pending focus intent will move
// focus away from id. Intents that resolve through a focusDelegate chain back
// to id do not leave it. A node that carries its own delegate never takes the
// same-ID shortcut because it may have just stopped being focusable.
func (w *Window) hasPendingFocusLeaving(id NodeID) bool {
	if w == nil || !id.Valid() {
		return true
	}
	if w.focus.deferred.active && id == w.focus.nodeID {
		return true
	}
	p := w.focus.pending
	switch p.kind {
	case focusIntentNone:
		return false
	case focusIntentBlur:
		return true
	case focusIntentNode:
		if w.pipeline == nil || w.pipeline.tree == nil {
			return p.nodeID != id
		}
		t := w.pipeline.tree
		if p.nodeID == id && nodeFocusDelegate(t.arena.resolve(id)) == nil {
			return false
		}
		var resolveRef func(*Ref) NodeID
		if w.pipeline.handleIndex.open {
			resolveRef = w.pipeline.frameRefID
		}
		target := resolveFocusTarget(t, t.arena.resolve(p.nodeID), resolveRef)
		return target == nil || target.id != id
	case focusIntentRef:
		if w.pipeline == nil || w.pipeline.tree == nil || p.ref == nil {
			return true
		}
		t := w.pipeline.tree
		var resolveRef func(*Ref) NodeID
		if w.pipeline.handleIndex.open {
			resolveRef = w.pipeline.frameRefID
		}
		rawID := lookupTreeRef(t, p.ref, resolveRef)
		if rawID == id && nodeFocusDelegate(t.arena.resolve(id)) == nil {
			return false
		}
		if !rawID.Valid() {
			return true
		}
		target := resolveFocusTarget(t, t.arena.resolve(rawID), resolveRef)
		return target == nil || target.id != id
	default:
		return false
	}
}

// inboundFocusNode resolves the focused node for inbound IME events, host
// queries, and platform sync, returning nil once a pending intent is moving
// focus away. Frame rendering, the Oracle, and the L0 key guard read settled
// focus through activeIMEForNode instead, because a pending intent may still be
// rejected.
func (w *Window) inboundFocusNode(t *treeStore) *RenderNode {
	if w == nil || t == nil || w.hasPendingFocusLeaving(w.focus.nodeID) {
		return nil
	}
	return t.arena.resolve(w.focus.nodeID)
}

func (w *Window) isIMEComposingNode(id NodeID) bool {
	t := w.liveTreeForIME()
	return t != nil && w.activeIMEForNode(t, t.arena.resolve(id)) != nil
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

func imeCaretAnchorView(v editableDocView, comp imeCompView) (int, text.Affinity) {
	if comp.active {
		return v.sel.Range().Start + comp.selEnd, text.AffinityStrong
	}
	return v.sel.Focus, v.aff
}

func imeQueryCaretAnchor(v editableDocView, comp *imeComposition) (int, text.Affinity) {
	if comp != nil && comp.active {
		return v.sel.Range().Start + comp.selEnd, text.AffinityStrong
	}
	return v.sel.Focus, v.aff
}

func (p *framePipeline) activeIMEView(n *RenderNode) imeCompView {
	if p == nil || p.tree == nil || n == nil {
		return imeCompView{}
	}
	if ec := n.editableCold(); ec == nil || ec.proj.breaksIME() {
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
	if w.ime.comp.nodeID != n.id || w.focus.nodeID != n.id {
		return nil
	}
	if n.cold.editable.proj.breaksIME() {
		return nil
	}
	if !canAcceptIME(t, n) || n.cold.editable.state != w.ime.comp.statePtr {
		return nil
	}
	return &w.ime.comp
}

// activeIMESink returns the outbound text-input sink. Real windows (host !=
// nil) stay silent until their inbound IME handlers are wired in M1.7b, so the
// OS IME is never enabled for a window that would drop its commits.
func (w *Window) activeIMESink() imeHostSink {
	if w == nil {
		return nil
	}
	if w.ime.host.sink != nil {
		return w.ime.host.sink
	}
	if w.plat != nil && w.host == nil {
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
	switch sink := w.activeIMESink().(type) {
	case nil, *bridgeIMESink:
		return true
	default:
		_, ok := sink.(platform.CompositionController)
		return ok
	}
}

func (w *Window) setCommitCompositionOnBlur(v bool) {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.setCommitCompositionOnBlur")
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
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.setIMECaptureHook")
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
	if w == nil || w.closed || w.hidden || !w.active || w.pipeline == nil || w.isModalBlocked() {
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
	if t == nil || !w.isVisibleActive() || w.hasPendingFocusLeaving(w.focus.nodeID) {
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

// syncIMEAfterControlledCommit publishes the invalidation in memory. The frame
// already hid preedit, and platform sync and any wake belong to the frame exit.
func (w *Window) syncIMEAfterControlledCommit(t *treeStore, nodeID NodeID, state *TextFieldState, textMutated, selMutated, epochChanged, skipPaint bool) {
	brokeComp := w.ime.comp.active && (w.ime.comp.statePtr == state || w.ime.comp.nodeID == nodeID)
	compState := w.ime.comp.statePtr
	if brokeComp {
		prevID := w.ime.comp.nodeID
		w.ime.comp.clear()
		if skipPaint || prevID != nodeID || compState != state {
			t.markDirty(t.arena.resolve(prevID), dirtyPaint)
		}
	}
	if (brokeComp || epochChanged) && w.ime.session.id != 0 && (w.ime.session.statePtr == state || (brokeComp && w.ime.session.statePtr == compState)) {
		w.rotateActiveIMESession()
	}
	invalidate := textMutated || brokeComp || epochChanged
	if !invalidate && !selMutated {
		return
	}
	if !brokeComp && !w.isStateFocusedEditable(state) {
		return
	}
	w.ime.editSeq++
	if invalidate {
		w.ime.externalInvalidation++
	}
	w.noteIMEPendingChangeCause(platform.TextChangeExternal)
	w.ime.queryCache.clear()
	w.markIMESyncDirty()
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

func commitNeedsEditSeq(ev *platform.IMECommitEvent) bool {
	return ev.HasReplaceRange || ev.DeleteBefore > 0 || ev.DeleteAfter > 0 ||
		(ev.HasNextPreedit && ev.NextPreedit.HasReplaceRange)
}

func batchOpNeedsEditSeq(op *platform.IMEBatchOp) bool {
	switch op.Kind {
	case platform.IMEBatchOpSelect:
		return true
	case platform.IMEBatchOpPreedit:
		return op.Preedit.HasReplaceRange
	case platform.IMEBatchOpCommit:
		return commitNeedsEditSeq(&op.Commit)
	default:
		return false
	}
}

// pendingIMENeedsEditSeq reports whether in carries absolute document offsets or
// surrounding-delete lengths, which any foreign selection or text edit invalidates.
func pendingIMENeedsEditSeq(in *pendingIMEInput) bool {
	if in == nil {
		return false
	}
	switch in.op {
	case imeOpPreedit:
		return in.preedit.HasReplaceRange
	case imeOpCommit:
		return commitNeedsEditSeq(&in.commit)
	case imeOpSelect, imeOpReplaceText, imeOpSelectText:
		return true
	case imeOpBatchEdit:
		for i := range in.batch.Ops {
			if batchOpNeedsEditSeq(&in.batch.Ops[i]) {
				return true
			}
		}
	}
	return false
}

func (w *Window) captureIMEIdentity(targetID NodeID) imeEventIdentity {
	return imeEventIdentity{
		session:  w.ime.session.id,
		targetID: targetID,
		extSeq:   w.ime.externalInvalidation,
		editSeq:  w.ime.editSeq,
	}
}

func (w *Window) matchesIMEIdentity(id imeEventIdentity, absoluteOffsets bool) bool {
	return id.session != 0 &&
		id.session == w.ime.session.id &&
		id.targetID == w.focus.nodeID &&
		id.extSeq == w.ime.externalInvalidation &&
		(!absoluteOffsets || id.editSeq == w.ime.editSeq)
}

// canContinueIMEEvent is the single gate between steps of one synchronous
// compound IME event (batch ops, replace-range preedit, commit follow-up
// preedit): user callbacks run between steps and may close the window, move
// focus, or rewrite the document the remaining steps were computed against.
func (w *Window) canContinueIMEEvent(id imeEventIdentity, absoluteOffsets bool) bool {
	return !w.closed &&
		!w.input.dispatchRevoked() &&
		w.matchesIMEIdentity(id, absoluteOffsets) &&
		!w.hasPendingFocusLeaving(id.targetID)
}

func (w *Window) enqueuePendingIMEInput(in pendingIMEInput) {
	t := w.input.tree()
	if t == nil || in.session == 0 || in.session != w.ime.session.id {
		return
	}
	fn := t.arena.resolve(w.focus.nodeID)
	if !canPublishTextInput(t, fn) {
		return
	}
	if editableIsSecure(fn) && (in.op != imeOpCommit || !isAllowedSecureIMECommit(in.commit)) {
		return
	}
	in.identity = w.captureIMEIdentity(fn.id)
	in.statePtr = fn.cold.editable.state
	in.focusSeq = w.focus.pendingSeq
	in.preedit = clonePreeditEvent(in.preedit)
	in.commit = cloneIMECommitEvent(in.commit)
	in.batch = cloneIMEBatchEditEvent(in.batch)
	w.input.enqueuePendingInput(pendingInput{
		kind: inputKindIME,
		ime:  &in,
	})
}

func (w *Window) matchesPendingIMEIdentity(in *pendingIMEInput) bool {
	if in == nil || !w.isVisibleActive() || w.focus.pendingSeq != in.focusSeq ||
		!w.matchesIMEIdentity(in.identity, pendingIMENeedsEditSeq(in)) {
		return false
	}
	t := w.input.tree()
	if t == nil {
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
	w.runControlledIMEInput(in)
	return false
}

func (w *Window) runControlledIMEInput(in *pendingIMEInput) {
	r := &w.input
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	r.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	r.activeAllowHiddenInactive = w.isInExitCommitScope(in.session)
	completed := false
	defer func() {
		w.finishInputDispatch(completed)
	}()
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
	completed = true
}

// submitIMEInput is the single admission point for inbound IME events. Within
// the exit-commit scope only preedit and commit events are dispatched, and only
// in-line; otherwise a busy engine queues the event for identity-checked replay.
func (w *Window) submitIMEInput(in pendingIMEInput) {
	if (in.op == imeOpPreedit || in.op == imeOpCommit) && w.isInExitCommitScope(in.session) {
		if w.canAcceptControlledIMEInput() {
			w.runControlledIMEInput(&in)
		}
		return
	}
	if in.session == 0 || in.session != w.ime.session.id || !w.isVisibleActive() {
		return
	}
	if !w.input.canAcceptSyncInput() {
		w.enqueuePendingIMEInput(in)
		return
	}
	w.runControlledIMEInput(&in)
	w.drainPendingInputsAtSafeExit()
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
	w.submitIMEInput(pendingIMEInput{op: imeOpPreedit, session: ev.Session, preedit: ev})
}

func (w *Window) sendIMECommit(ev platform.IMECommitEvent) {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.sendIMECommit")
	if !platform.ValidateIMECommitEvent(ev) {
		return
	}
	w.submitIMEInput(pendingIMEInput{op: imeOpCommit, session: ev.Session, commit: ev})
}

func (w *Window) sendIMESelect(ev platform.IMESelectEvent) {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.sendIMESelect")
	if !platform.ValidateIMESelectEvent(ev, w.ime.session.id) {
		return
	}
	w.submitIMEInput(pendingIMEInput{op: imeOpSelect, session: ev.Session, sel: ev})
}

func (w *Window) sendIMEBatchEdit(ev platform.IMEBatchEditEvent) {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.sendIMEBatchEdit")
	if !platform.ValidateIMEBatchEditEvent(ev, w.ime.session.id) {
		return
	}
	w.submitIMEInput(pendingIMEInput{op: imeOpBatchEdit, session: ev.Session, batch: ev})
}

func (w *Window) sendReplaceText(start, end int, replacement string) {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.sendReplaceText")
	w.submitIMEInput(pendingIMEInput{op: imeOpReplaceText, session: w.ime.session.id, start: start, end: end, text: replacement})
}

func (w *Window) sendSelectText(start, end int) {
	if w == nil || w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.sendSelectText")
	w.submitIMEInput(pendingIMEInput{op: imeOpSelectText, session: w.ime.session.id, start: start, end: end})
}

// dispatchPreeditEvent updates Window.ime.comp for an active IME session
// (M2.5-editor seam symbol).
func (w *Window) dispatchPreeditEvent(ev platform.PreeditEvent) {
	_ = w.dispatchPreeditEventStep(ev)
}

func (w *Window) dispatchPreeditEventStep(ev platform.PreeditEvent) bool {
	r := &w.input
	t := r.tree()
	if t == nil || r.dispatchRevoked() || ev.Session == 0 || ev.Session != w.ime.session.id {
		return false
	}
	wasActive := w.ime.comp.active
	fn := t.arena.resolve(w.focus.nodeID)
	accepts := canAcceptIME(t, fn)
	if accepts {
		if w.hasPendingFocusLeaving(fn.id) {
			// Preserve existing w.ime.comp while focus is leaving so migrateActiveEditSession
			// settles it according to blur policy instead of dropping text.
			return false
		}
		r.clearEditableClickRecord()
		if !utf8.ValidString(ev.Text) {
			w.reportWindowError(errInvalidUTF8Text)
			return false
		}
	}
	if !accepts || ev.Text == "" {
		if wasActive {
			w.discardCompositionInFrame(t)
			w.wakeIfNeedsNextFrame()
		}
		return accepts
	}
	state := fn.cold.editable.state
	if r.editable.drag.active {
		r.stopEditableDrag()
	}
	if !wasActive && ev.HasReplaceRange {
		identity := w.captureIMEIdentity(fn.id)
		if !w.applyPreeditInitialReplaceRange(t, fn, state, ev) || !w.canContinueIMEEvent(identity, true) {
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

// applyPreeditInitialReplaceRange selects the committed range a new composition
// replaces. Like resolveIMECommitRange it reports and refuses an invalid range.
func (w *Window) applyPreeditInitialReplaceRange(t *treeStore, fn *RenderNode, state *TextFieldState, ev platform.PreeditEvent) bool {
	if err := validateTextRange(state.text, TextRange{Start: ev.ReplaceStart, End: ev.ReplaceEnd}); err != nil {
		w.reportWindowError(err)
		return false
	}
	nextSel := snapSelectionToGraphemes(state.text, TextSelection{Anchor: ev.ReplaceStart, Focus: ev.ReplaceEnd})
	w.withIMEEditOrigin(func() {
		w.applyEditableSelectionMode(t, fn.id, nextSel, text.AffinityStrong, false, 0, false)
	})
	return true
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
	r.clearEditableClickRecord()
	if !utf8.ValidString(ev.Text) || (ev.HasNextPreedit && !utf8.ValidString(ev.NextPreedit.Text)) {
		w.reportWindowError(errInvalidUTF8Text)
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
	identity := w.captureIMEIdentity(fn.id)
	if rng.Start != rng.End || ev.Text != "" {
		w.withIMEEditOrigin(func() {
			w.applyEditableEdit(t, fn.id, rng, ev.Text, merge)
		})
	}
	w.ime.queryCache.clear()
	w.markIMESyncDirty()
	w.wakeIfNeedsNextFrame()
	if ev.HasNextPreedit {
		return w.canContinueIMEEvent(identity, ev.NextPreedit.HasReplaceRange) &&
			w.dispatchPreeditEventStep(ev.NextPreedit)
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
	fn := w.inboundFocusNode(t)
	if !canAcceptIME(t, fn) || !w.prevalidateIMEBatchEdit(ev) {
		return
	}
	identity := w.captureIMEIdentity(fn.id)
	for i := range ev.Ops {
		op := &ev.Ops[i]
		if !w.canContinueIMEEvent(identity, batchOpNeedsEditSeq(op)) || !w.dispatchIMEBatchOp(op) {
			return
		}
	}
}

func (w *Window) dispatchIMEBatchOp(op *platform.IMEBatchOp) bool {
	switch op.Kind {
	case platform.IMEBatchOpPreedit:
		return w.dispatchPreeditEventStep(op.Preedit)
	case platform.IMEBatchOpCommit:
		return w.dispatchIMECommitEvent(op.Commit)
	case platform.IMEBatchOpSelect:
		return w.dispatchIMESelectEvent(op.Select)
	default:
		return false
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
	fn := w.inboundFocusNode(t)
	if !canAcceptIME(t, fn) {
		return
	}
	r.clearEditableClickRecord()
	if !utf8.ValidString(replacement) {
		w.reportWindowError(errInvalidUTF8Text)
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
	fn := w.inboundFocusNode(t)
	if fn == nil || fn.kind != kindEditableText || !canReceiveFocus(t, fn) || editablePrivacyBlocked(fn) || editableIsSecure(fn) {
		return false
	}
	ec := fn.cold.editable
	if ec == nil || ec.state == nil {
		return false
	}
	r.clearEditableClickRecord()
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
	if r == nil || r.win == nil || r.win.closed || r.inActiveDispatchRevoked() {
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
		var tChanged, sChanged, accepted bool
		var err error
		ec.withStrictEditMutation(w, targetID, expectedState, func() bool {
			tChanged, sChanged, accepted, err = expectedState.applyFilteredEdit(
				oldSel.Range(), compText, ec.spec.InputFilter, multi, allowTab, editMergeNone,
			)
			return tChanged
		})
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
	if hidden {
		w.ime.pendingActivate = false
	} else {
		w.clearPendingParentHideVisibleSubtree()
	}
	if w.ime.lifeDepth == 0 {
		if w.hidden == hidden {
			return
		}
		w.ime.nativeVisDirty = true
		w.ime.desiredHidden = hidden
		w.ime.desiredActive = w.active
		w.convergeLifecycleState()
		return
	}
	if w.ime.desiredHidden != hidden || w.hidden != hidden {
		w.ime.nativeVisDirty = true
	}
	w.ime.desiredHidden = hidden
}

func (w *Window) setDesiredActive(active bool) {
	if w == nil || w.closed {
		return
	}
	if w.headless && !active && w.ime.pendingActivate {
		if w.app != nil {
			w.app.modal.setSyncDirty()
		}
		w.ime.pendingActivate = false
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
	if !active && w.active && w.host != nil && w.host.state == realWinClosing {
		// A native close re-entered an in-flight hide/deactivate from a composition
		// callback. The core is destroyed before the outer convergence loop resumes,
		// so the deactivation paired with the last activation (ADR-066) is committed,
		// flushed, and reported here.
		w.discardCompositionInFrame(w.pipeline.tree)
		w.commitDeactivate()
		w.flushPostAndPendingAtSafeExit()
		w.notifyOnActiveChange(false)
	}
}

func (w *Window) convergeLifecycleState() {
	completed := false
	w.ime.convergeDepth++
	defer func() {
		w.ime.convergeDepth--
		if completed {
			w.flushNativeLifecycle()
		} else {
			w.onConvergencePanic()
		}
	}()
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
	switch {
	case w.input.flush.phase == flushRunning:
		w.wakeIfPendingDeferredWork()
	case needFlushPost || hasDeferred:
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
	completed = true
}

// needsNativeVisibilitySync reports whether w's native window visibility must
// be synchronized with w.effectiveHidden().
func (w *Window) needsNativeVisibilitySync() bool {
	if w == nil || w.closed || w.plat == nil || w.isRealHostUnavailable() {
		return false
	}
	if _, permit := w.admitWindowOutbound(); permit != outboundNative {
		return false
	}
	return w.ime.nativeVisUnknown || w.effectiveHidden() != w.ime.nativeHidden
}

// runNativeVisibilityOutbound is the single Core->Platform visibility outbound
// primitive. It enforces per-window single-flight native visibility dispatch via
// nativeVisInFlight, updates nativeHidden optimistically, holds convergeDepth
// so synchronous platform callbacks cannot interleave nested native calls, marks
// nativeVisUnknown on panic without guessing a rollback (e.g. Win32 Hide() may
// complete SW_HIDE before rethrowing), and flushes deferred lifecycle work once
// the outermost barrier exits cleanly.
func (w *Window) runNativeVisibilityOutbound(targetHidden bool, call func(platform.Window)) {
	pw, permit := w.admitWindowOutbound()
	if permit != outboundNative || w.closed || w.isRealHostUnavailable() {
		return
	}
	if w.ime.nativeVisInFlight {
		if targetHidden != w.ime.nativeHidden || w.needsNativeVisibilitySync() {
			w.ime.nativeVisDirty = true
		}
		return
	}
	w.ime.nativeVisInFlight = true
	w.ime.nativeHidden = targetHidden
	done := false
	w.ime.convergeDepth++
	defer func() {
		w.ime.convergeDepth--
		w.ime.nativeVisInFlight = false
		if !done {
			w.ime.nativeVisUnknown = true
			if w.ime.convergeDepth == 0 && w.ime.lifeDepth == 0 {
				w.onConvergencePanic()
			} else if w.app != nil && w.app.canAcceptWindow() {
				w.app.modal.setReconcileDirty()
				w.app.modal.setSyncDirty()
			}
			return
		}
		if w.ime.convergeDepth == 0 && w.ime.lifeDepth == 0 && w.hasPendingNativeLifecycleWork() {
			if w.needsNativeVisibilitySync() {
				w.ime.nativeVisDirty = true
			}
			w.flushNativeLifecycle()
		}
	}()
	call(pw)
	done = true
	w.ime.nativeVisUnknown = false
}

// dispatchNativeHide is the sole Core->Platform native Hide outlet.
func (w *Window) dispatchNativeHide() {
	if w == nil || w.closed || !w.effectiveHidden() || w.isRealHostUnavailable() {
		return
	}
	w.runNativeVisibilityOutbound(true, func(pw platform.Window) {
		pw.Hide()
	})
}

// dispatchNativeShowWithoutActivating is the sole Core->Platform non-activating
// reveal outlet (falling back to Activate on backends without NonActivatingShowWindow).
func (w *Window) dispatchNativeShowWithoutActivating() {
	if !w.isLiveVisibleModalWindow() || w.isRealHostUnavailable() {
		return
	}
	w.runNativeVisibilityOutbound(false, func(pw platform.Window) {
		if nas, ok := pw.(platform.NonActivatingShowWindow); ok {
			nas.ShowWithoutActivating()
			return
		}
		pw.Activate()
	})
}

// dispatchNativeActivate is the sole Core->Platform native Activate outlet.
func (w *Window) dispatchNativeActivate() {
	if !w.isLiveVisibleModalWindow() || w.isRealHostUnavailable() {
		return
	}
	w.runNativeVisibilityOutbound(false, func(pw platform.Window) {
		pw.Activate()
	})
}

// onConvergencePanic runs at the outermost convergence unwind without issuing
// any secondary user callbacks or native window calls. It clears per-convergence
// intent bits and schedules a bounded App safepoint whenever visibility,
// parent-child hide/restore topology, or modal state requires reconciliation.
func (w *Window) onConvergencePanic() {
	if w.ime.lifeDepth > 0 || w.ime.convergeDepth > 0 {
		return
	}
	hadVis := w.ime.nativeVisDirty
	w.ime.nativeVisDirty = false
	w.ime.pendingActivate = false
	if w.app == nil || !w.app.canAcceptWindow() {
		return
	}
	if w.closed || w.isRealHostUnavailable() {
		if w.app.hasPendingModalSafepointWork() {
			w.app.scheduleModalSyncSafepoint()
		}
		return
	}
	needReconcile := hadVis ||
		w.needsNativeVisibilitySync() ||
		(!w.effectiveHidden() && w.hasReachableChildHiddenByParent()) ||
		(!w.effectiveHidden() && w.meta.modalFlags&winModalPendingParentHide != 0) ||
		w.hasPendingParentHideSubtree()
	if needReconcile {
		w.app.modal.setReconcileDirty()
		w.app.modal.setSyncDirty()
	}
	if w.app.hasPendingModalSafepointWork() {
		w.app.scheduleModalSyncSafepoint()
	}
}

func (w *Window) hasPendingNativeLifecycleWork() bool {
	return w.ime.nativeVisDirty ||
		w.ime.pendingActivate ||
		w.needsNativeVisibilitySync() ||
		(!w.effectiveHidden() && w.hasReachableChildHiddenByParent()) ||
		w.hasPendingParentHideSubtree()
}

func (w *Window) presentVisibleLifecycle(wantAct bool, restored []*Window) {
	if !w.isLiveVisibleModalWindow() {
		return
	}
	if wantAct {
		needRevealSelf := w.needsNativeVisibilitySync() || (w.host != nil && !w.host.platVisible)
		w.presentActivatedSubtree(needRevealSelf, restored)
		return
	}
	if w.needsNativeVisibilitySync() {
		w.dispatchNativeShowWithoutActivating()
		if !w.isLiveVisibleModalWindow() {
			return
		}
	}
	if len(restored) > 0 {
		w.presentRestoredSubtreeOnly(restored)
	}
}

func (w *Window) flushNativeLifecycleStep(visDirty, wantAct bool) {
	if w.effectiveHidden() {
		w.meta.modalFlags &^= winModalPendingParentHide
		if w.hasPendingParentHideSubtree() {
			w.drainPendingParentHideSubtree()
			if w.closed || !w.effectiveHidden() {
				return
			}
		}
		if w.app != nil && (visDirty || w.app.modal.syncDirty()) {
			w.app.syncModalState()
			if w.closed || !w.effectiveHidden() {
				return
			}
		}
		if w.needsNativeVisibilitySync() {
			w.dispatchNativeHide()
		}
		return
	}
	var restored []*Window
	if w.hasReachableChildHiddenByParent() {
		restored = w.convergeHiddenByParentSubtree()
		if w.closed || w.effectiveHidden() {
			return
		}
	}
	if w.app != nil && (visDirty || wantAct || len(restored) > 0 || w.app.modal.syncDirty()) {
		w.app.syncModalState()
		if w.closed || w.effectiveHidden() {
			return
		}
	}
	w.presentVisibleLifecycle(wantAct, restored)
}

// flushNativeLifecycle is the sole synchronous outlet of Window.Hide,
// Window.Activate, and lifecycle visibility changes to the native window.
// It runs only at the outermost convergence boundary and loops boundedly until
// core visibility, hiddenByParent subtrees, modal state, and native visibility
// all agree.
func (w *Window) flushNativeLifecycle() {
	if w.ime.lifeDepth > 0 || w.ime.convergeDepth > 0 || w.ime.nativeVisInFlight {
		return
	}
	if w.closed || w.isRealHostUnavailable() {
		w.ime.nativeVisDirty = false
		w.ime.pendingActivate = false
		return
	}
	if !w.ime.nativeVisDirty && !w.ime.pendingActivate &&
		(w.effectiveHidden() || !w.hasReachableChildHiddenByParent()) &&
		!w.hasPendingParentHideSubtree() {
		return
	}
	completed := false
	w.ime.convergeDepth++
	defer func() {
		w.ime.convergeDepth--
		if !completed {
			if w.app != nil && w.app.canAcceptWindow() {
				w.app.modal.setReconcileDirty()
				w.app.modal.setSyncDirty()
			}
			w.onConvergencePanic()
		}
	}()
	for range maxIMELifecycleConvergeItr {
		if w.closed || w.isRealHostUnavailable() {
			w.ime.nativeVisDirty = false
			w.ime.pendingActivate = false
			completed = true
			return
		}
		visDirty := w.ime.nativeVisDirty
		wantAct := w.ime.pendingActivate
		w.ime.nativeVisDirty = false
		w.ime.pendingActivate = false
		w.flushNativeLifecycleStep(visDirty, wantAct)
		if w.closed || w.isRealHostUnavailable() {
			w.ime.nativeVisDirty = false
			w.ime.pendingActivate = false
			completed = true
			return
		}
		if !w.hasPendingNativeLifecycleWork() {
			completed = true
			return
		}
	}
	if w.app != nil && w.app.canAcceptWindow() {
		w.app.modal.setReconcileDirty()
		w.app.modal.setSyncDirty()
		w.app.scheduleModalSyncSafepoint()
	}
	completed = true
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

// settleIMEForModalBlock ends text input on a window a modal file panel has just
// blocked: the composition settles by blur policy (or is discarded while a flush
// forbids callbacks) and the session is withdrawn from the platform, so nothing
// is left composing behind the panel. It reports whether w is still open.
func (w *Window) settleIMEForModalBlock() bool {
	if w.input.flush.phase == flushRunning {
		w.discardCompositionInFrame(w.pipeline.tree)
	} else {
		w.finishComposition(compEndByPolicy)
	}
	if w.closed {
		return false
	}
	w.clearIMESession()
	w.syncIMEOnInactiveExit()
	return true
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
	p.tree.imeNeedsResolve = false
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

// imeFieldGeometry carries the focused field's content box in node-local and
// window coordinates; textBaseY is the unscrolled multi-line text origin.
type imeFieldGeometry struct {
	bounds       Rect
	localContent Rect
	content      Rect
	textBaseY    float32
}

func imeFieldGeometryOf(t *treeStore, fn *RenderNode) (imeFieldGeometry, bool) {
	bounds, ok := nodeWindowBounds(t, fn)
	if !ok {
		return imeFieldGeometry{}, false
	}
	padBox, localContent, pad := editablePaddingAndContentRect(fn)
	dx := bounds.X - fn.bounds.X
	dy := bounds.Y - fn.bounds.Y
	content := localContent
	content.X += dx
	content.Y += dy
	return imeFieldGeometry{
		bounds:       bounds,
		localContent: localContent,
		content:      content,
		textBaseY:    padBox.Y + dy + pad[0],
	}, true
}

func (w *Window) computeDesiredTextInput(t *treeStore) (imeTextInputSync, platform.TextInput) {
	fn := w.inboundFocusNode(t)
	if !canPublishTextInput(t, fn) {
		w.clearIMESession()
		return imeTextInputSync{}, platform.TextInput{}
	}
	geom, ok := imeFieldGeometryOf(t, fn)
	if !ok {
		w.clearIMESession()
		return imeTextInputSync{}, platform.TextInput{}
	}
	fieldRect := geom.content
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
	caret, _ := w.computeCaretBox(t, fn, geom, false)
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
		caretX:            caret.X,
		caretY:            caret.Y,
		caretH:            caret.Height,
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
		CaretX:    caret.X,
		CaretY:    caret.Y,
		CaretH:    caret.Height,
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

func (w *Window) imeTextInputFocused(id string) bool {
	t, fn := w.liveIMEQueryNode()
	return fn != nil && imeFieldID(t, fn) == id
}

func (w *Window) isLiveForExitCommitRead() bool {
	return w != nil &&
		!w.closed &&
		!w.hidden &&
		w.active &&
		w.app != nil &&
		w.pipeline != nil &&
		!w.app.isVerifyReadOnly() &&
		!w.isModalBlocked()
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
	fn := w.inboundFocusNode(t)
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
	doc := fn.cold.editable.frameDocView()
	rng := doc.sel.Range()
	reversed := doc.sel.Anchor > doc.sel.Focus
	if comp := w.activeIMEForNode(t, fn); comp != nil {
		textWithPreedit := composeIMEText(doc.text, doc.sel, comp.text)
		return platform.TextState{
			Text:              textWithPreedit,
			SelStart:          rng.Start + comp.selStart,
			SelEnd:            rng.Start + comp.selEnd,
			MarkStart:         rng.Start,
			MarkEnd:           rng.Start + len(comp.text),
			SelectionReversed: reversed,
		}
	}
	return platform.TextState{
		Text:              doc.text,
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
	doc := ec.frameDocView()
	scale := normalizeScale(t.presentedScale)
	rtl := fn.effectiveLayoutDir() == LayoutDirectionRightToLeft
	multi := ec.effectiveMultiLine()
	comp := w.activeIMEForNode(t, fn)
	env := w.pipeline.textLayoutEnv(ec.textScaleFixed)
	activeFocus := fn.flags&flagHasFocus != 0 && w.active

	maxWidthPx := float32(0)
	if multi {
		maxWidthPx = editableWrapWidthPx(localContentRect.Width, scale)
	}
	wantLayoutKey := ec.makeLayoutKey(scale, maxWidthPx, rtl, multi, env)

	base := imeQueryLayout{multi: multi, scale: scale, rtl: rtl, env: env, comp: comp}
	if ql, ok := mainTreeIMELayout(ec, doc, base, &wantLayoutKey); ok {
		return refreshIMEQueryScrollX(ec, doc, ql, localContentRect, activeFocus), true
	}

	preeditRev := uint64(0)
	if comp != nil {
		preeditRev = comp.rev
	}
	cacheKey := imeQueryCacheKey{
		nodeID:     fn.id,
		statePtr:   state,
		textRev:    doc.textRev,
		sel:        doc.sel,
		aff:        doc.aff,
		preeditRev: preeditRev,
		layoutKey:  wantLayoutKey,
		contentW:   localContentRect.Width,
		contentH:   localContentRect.Height,
		textAlign:  ec.textAlign,
	}
	if w.ime.queryCache.valid && w.ime.queryCache.key == cacheKey {
		return w.buildQueryLayoutFromCache(ec, doc, base, localContentRect, activeFocus), true
	}
	if allowCacheWrite && ec.proj.kind == controlledProjNone && w.canWriteIMEQueryCache() && w.imeFonts() != nil {
		w.populateIMEQueryCache(ec, doc, comp, cacheKey, maxWidthPx, scale, rtl, multi, env)
		if w.ime.queryCache.valid {
			return w.buildQueryLayoutFromCache(ec, doc, base, localContentRect, activeFocus), true
		}
	}
	ql, ok := mainTreeIMELayout(ec, doc, base, nil)
	if !ok {
		return ql, false
	}
	return refreshIMEQueryScrollX(ec, doc, ql, localContentRect, activeFocus), true
}

func (w *Window) imeFonts() *text.FontSystem {
	if w == nil || w.pipeline == nil {
		return nil
	}
	return w.pipeline.fonts
}

// mainTreeIMELayout fills ql from the layout the frame pipeline already resolved
// on ec, failing closed on any document, selection, or preedit revision mismatch.
// A nil wantKey also accepts a layout built under an older layout key. Its scroll
// is the frame one: equal to the committed scroll between frames, and the scroll
// being painted while a paint callback queries.
func mainTreeIMELayout(ec *editableCold, doc editableDocView, ql imeQueryLayout, wantKey *editableLayoutKey) (imeQueryLayout, bool) {
	if ql.comp != nil {
		pe := ec.preedit
		if !pe.matchesBase(ec.state) || pe.preeditRev != ql.comp.rev || (wantKey != nil && pe.layoutKey != *wantKey) {
			return imeQueryLayout{}, false
		}
		ql.doc, ql.para, ql.breakMap, ql.blocks, ql.scrollX = pe.doc, pe.para, pe.breakMap, pe.blocks, pe.frameScrollX
	} else {
		if ec.layoutTextRev != doc.textRev || (wantKey != nil && ec.layoutKey != *wantKey) {
			return imeQueryLayout{}, false
		}
		ql.doc, ql.para, ql.breakMap, ql.blocks, ql.scrollX = doc.text, ec.para, ec.breakMap, ec.blocks, ec.frameScrollX
	}
	if ql.multi {
		return ql, ql.blocks != nil
	}
	return ql, ql.para != nil
}

// refreshIMEQueryScrollX replaces the resolved scroll of a main-tree layout
// with the one the next frame settles on when any input to the single-line
// scroll changed since the frame that resolved ec.
func refreshIMEQueryScrollX(ec *editableCold, doc editableDocView, ql imeQueryLayout, localContentRect Rect, activeFocus bool) imeQueryLayout {
	if ql.multi || ql.comp != nil {
		return ql
	}
	sig := &ec.resolvedSig
	if !ec.resolved ||
		sig.preeditActive ||
		sig.state != ec.state ||
		sig.activeFocus != activeFocus ||
		sig.textRev != doc.textRev ||
		sig.sel != doc.sel ||
		sig.aff != doc.aff ||
		sig.contentW != localContentRect.Width ||
		sig.textAlign != ec.textAlign {
		ql.scrollX = imeQueryScrollX(ec, doc, ql, ec.committedScrollX, localContentRect, activeFocus)
	}
	return ql
}

func (w *Window) buildQueryLayoutFromCache(ec *editableCold, doc editableDocView, ql imeQueryLayout, localContentRect Rect, activeFocus bool) imeQueryLayout {
	qc := &w.ime.queryCache
	ql.doc, ql.para, ql.breakMap, ql.blocks = qc.doc, qc.para, qc.breakMap, qc.blocks
	baseScrollX := ec.committedScrollX
	if ql.comp != nil && ec.preedit.matchesBase(ec.state) {
		baseScrollX = ec.preedit.committedScrollX
	}
	ql.scrollX = imeQueryScrollX(ec, doc, ql, baseScrollX, localContentRect, activeFocus)
	return ql
}

// imeQueryScrollX returns the horizontal scroll the next frame settles on for
// the current caret of ql's single-line layout, starting from baseScrollX.
// Admission reads effectiveActive; geometry reads w.active, the state on screen,
// so activeFocus must match the one caretRectForLayout anchors the line with.
func imeQueryScrollX(ec *editableCold, doc editableDocView, ql imeQueryLayout, baseScrollX float32, localContentRect Rect, activeFocus bool) float32 {
	if ql.multi || ql.para == nil || len(ql.para.Lines) == 0 {
		return 0
	}
	caretOff, caretAff := imeQueryCaretAnchor(doc, ql.comp)
	_, scrollX := computeSingleLineScrollX(
		&ql.para.Lines[0],
		origToProjOffset(caretOff, ql.breakMap),
		caretAff,
		baseScrollX,
		localContentRect,
		ql.scale,
		ec.textAlign,
		activeFocus,
		false,
		ec.redacted,
	)
	return scrollX
}

func (w *Window) populateIMEQueryCache(
	ec *editableCold,
	doc editableDocView,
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
	queryDoc := doc.text
	if comp != nil {
		queryDoc = composeIMEText(doc.text, doc.sel, comp.text)
	}
	st := ec.buildTextStyle(scale, rtl, env)
	if !multi {
		proj, bm := projectSingleLine(queryDoc, ec.obscured)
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
			doc:      queryDoc,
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
	if comp != nil && ec.blocks != nil && ec.layoutTextRev == doc.textRev && ec.layoutKey == key.layoutKey {
		rng := doc.sel.Range()
		blocks = ec.blocks.Clone()
		blocks.Update(queryDoc, nil, rng.Start, rng.End, rng.Start+len(comp.text))
	} else {
		blocks = fonts.NewBlocks(queryDoc, nil, st, opt)
	}
	w.ime.queryCache = imeQueryCache{
		valid:  true,
		key:    key,
		doc:    queryDoc,
		blocks: blocks,
	}
}

func (w *Window) computeCaretBox(t *treeStore, fn *RenderNode, geom imeFieldGeometry, allowCacheWrite bool) (Rect, bool) {
	ql, ok := w.resolveIMEQueryLayout(t, fn, geom.localContent, allowCacheWrite)
	if !ok {
		return Rect{}, false
	}
	ec := fn.cold.editable
	caretOff, caretAff := imeQueryCaretAnchor(ec.frameDocView(), ql.comp)
	caretOff = min(max(caretOff, 0), len(ql.doc))
	return w.caretRectForLayout(fn, ec, ql, geom.content, geom.textBaseY, caretOff, caretAff)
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
		focused := fn.flags&flagHasFocus != 0 && w.active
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
	geom, ok := imeFieldGeometryOf(t, fn)
	if !ok {
		return Rect{}, false
	}
	if editableIsSecure(fn) {
		return geom.content, true
	}
	if caret, ok := w.computeCaretBox(t, fn, geom, true); ok {
		return caret, true
	}
	return geom.content, true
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
	geom, ok := imeFieldGeometryOf(t, fn)
	if !ok {
		return platform.Rect{}, 0, 0, false
	}
	winContentRect, textBaseY := geom.content, geom.textBaseY
	ql, ok := w.resolveIMEQueryLayout(t, fn, geom.localContent, true)
	if !ok {
		return platform.Rect{}, 0, 0, false
	}
	ec := fn.cold.editable
	docLen := len(ql.doc)
	s, e := min(max(start, 0), docLen), min(max(end, 0), docLen)
	if e < s {
		s, e = e, s
	}
	if s == e {
		s = alignOffsetToRuneStart(ql.doc, s)
		e = s
	} else {
		s, e = alignOffsetToRuneStart(ql.doc, s), alignOffsetToRuneEnd(ql.doc, e)
	}
	if s == e {
		caretAff := text.AffinityStrong
		if caretOff, aff := imeQueryCaretAnchor(ec.frameDocView(), ql.comp); s == caretOff {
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
	focused := fn.flags&flagHasFocus != 0 && w.active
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
	geom, ok := imeFieldGeometryOf(t, fn)
	if !ok || !geom.bounds.Contains(Point{X: x, Y: y}) {
		return -1
	}
	winContentRect := geom.content
	ql, ok := w.resolveIMEQueryLayout(t, fn, geom.localContent, true)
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
		focused := fn.flags&flagHasFocus != 0 && w.active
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
	textOriginY := geom.textBaseY - scrollY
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
