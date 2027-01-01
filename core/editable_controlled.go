package core

import (
	"slices"

	"github.com/linuxsong/ambi/internal/text"
)

// A strict cycle can include several edits and callbacks before the next
// successful publish. Undo entries can be merged or cleared in place.
type strictFrameBaseline struct {
	active               bool
	state                *TextFieldState
	baseText             string
	baseSel              TextSelection
	baseAff              text.Affinity
	baseUndo             []undoEntry
	baseRedo             []undoEntry
	baseUndoBytes        int
	baseRedoBytes        int
	baseLastMerge        editMergeKind
	prevEditedSinceFocus bool
	baseHistoryClearRev  uint64
	postEditSel          TextSelection
	postEditAff          text.Affinity
	postCoalesceBreakRev uint64
	historyOnly          bool
	historyPostRev       uint64
	postSelMutationRev   uint64
}

func (ec *editableCold) withStrictEditMutation(w *Window, nodeID NodeID, state *TextFieldState, commit func() (textChanged bool)) {
	ec.withStrictMutation(w, nodeID, state, false, commit)
}

func (ec *editableCold) withStrictHistoryMutation(w *Window, nodeID NodeID, state *TextFieldState, commit func() (textChanged bool)) {
	ec.withStrictMutation(w, nodeID, state, true, commit)
}

func (ec *editableCold) withStrictMutation(w *Window, nodeID NodeID, state *TextFieldState, isHistoryOp bool, commit func() (textChanged bool)) {
	if ec.spec.Controlled.Mode != ControlledTextStrict {
		commit()
		return
	}
	var snap strictFrameBaseline
	if !ec.strictBase.active || ec.strictBase.state != state {
		edit := &w.focus.activeEdit
		snap = strictFrameBaseline{
			state: state, baseText: state.text, baseSel: state.sel, baseAff: state.affinity,
			baseUndo: slices.Clone(state.undo), baseRedo: slices.Clone(state.redo),
			baseUndoBytes: state.undoBytes, baseRedoBytes: state.redoBytes, baseLastMerge: state.lastMerge,
			prevEditedSinceFocus: edit.nodeID == nodeID && edit.state == state && edit.editedSinceFocus,
			baseHistoryClearRev:  state.historyClearRev,
			historyOnly:          isHistoryOp,
		}
	}
	barrier := ec.strictBase.active && ec.strictBase.state == state &&
		ec.strictBase.postCoalesceBreakRev != state.coalesceBreakRev
	// A rejected edit or a panicking filter must not install a baseline.
	if !commit() {
		return
	}
	if snap.state != nil {
		ec.strictBase = snap
	}
	b := &ec.strictBase
	if !isHistoryOp {
		b.historyOnly = false
	}
	if b.historyOnly {
		b.historyPostRev = state.textRev
	}
	b.postSelMutationRev = state.selMutationRev
	b.postEditSel, b.postEditAff = state.sel, state.affinity
	if !barrier {
		b.postCoalesceBreakRev = state.coalesceBreakRev
	}
	b.active = true
}

type controlledProjectionKind uint8

const (
	controlledProjNone controlledProjectionKind = iota
	controlledProjInit
	controlledProjStrictClear
	controlledProjStrictRevert
	controlledProjStrictRewrite
	controlledProjSync
	controlledProjEpochReset
)

type editableFrameProjection struct {
	kind         controlledProjectionKind
	text         string
	sel          TextSelection
	aff          text.Affinity
	textRev      uint64
	epochChanged bool
	textChanged  bool
	selChanged   bool
}

func (p editableFrameProjection) needsStateCommit() bool {
	return p.kind != controlledProjNone && p.kind != controlledProjEpochReset
}

func (p editableFrameProjection) changesText() bool { return p.textChanged }
func (p editableFrameProjection) changesSel() bool  { return p.selChanged }
func (p editableFrameProjection) breaksIME() bool {
	return p.kind != controlledProjNone && (p.changesText() || p.changesSel() || p.epochChanged)
}

type editableDocView struct {
	text      string
	sel       TextSelection
	aff       text.Affinity
	textRev   uint64
	projected bool
}

func (ec *editableCold) frameDocView() editableDocView {
	if p := ec.proj; p.needsStateCommit() {
		return editableDocView{p.text, p.sel, p.aff, p.textRev, true}
	}
	s := ec.state
	return editableDocView{s.text, s.sel, s.affinity, s.textRev, false}
}

func (s *TextFieldState) pristineForControlledInit() bool {
	return s.text == "" && s.textRev == 0 && s.sel == (TextSelection{}) && len(s.undo) == 0 && len(s.redo) == 0
}

// computeControlledProjection reads only the live state and the last published
// declaration. Repeated attempts before publish therefore see the same input.
func (ec *editableCold) computeControlledProjection() editableFrameProjection {
	c := ec.spec.Controlled
	if c.Mode == ControlledTextNone {
		return editableFrameProjection{}
	}
	s, b := ec.state, &ec.strictBase
	tracked := ec.controlledTracked && ec.controlledState == s
	p := editableFrameProjection{textRev: s.textRev, epochChanged: tracked && c.Epoch != ec.lastControlled.Epoch}
	if c.Mode == ControlledTextExternal && tracked && c.Text == ec.lastControlled.Text && !p.epochChanged {
		return p
	}
	switch {
	case !tracked && c.Text != "" && s.pristineForControlledInit():
		p.kind = controlledProjInit
	case c.Mode == ControlledTextStrict && b.active && b.state == s:
		switch {
		case s.historyClearRev != b.baseHistoryClearRev:
			p.kind = controlledProjStrictClear
		case b.historyOnly && s.textRev == b.historyPostRev && c.Text == s.text:
			// Parent accepted the pure Undo/Redo result verbatim: preserve its undo/redo stacks.
			if p.epochChanged {
				p.kind = controlledProjEpochReset
			}
			return p
		case c.Text == b.baseText:
			p.kind = controlledProjStrictRevert
		default:
			// Even an identical live value may have unpublished intermediate undo steps.
			p.kind = controlledProjStrictRewrite
		}
	case s.text != c.Text:
		p.kind = controlledProjSync
	case p.epochChanged:
		p.kind = controlledProjEpochReset
		return p
	default:
		return p
	}
	p.text = c.Text
	rejected := p.kind == controlledProjStrictRevert ||
		(p.kind == controlledProjStrictClear && c.Text == b.baseText)
	switch {
	case p.kind == controlledProjInit:
		p.sel, p.aff = CollapsedSelection(len(c.Text)), text.AffinityStrong
	case rejected && s.sel == b.postEditSel && s.affinity == b.postEditAff && s.selMutationRev == b.postSelMutationRev:
		p.sel, p.aff = b.baseSel, b.baseAff
	default:
		p.sel, p.aff = clampAndSnapSelection(c.Text, s.sel), s.affinity
	}
	p.textChanged = p.text != s.text
	p.selChanged = p.sel != s.sel || p.aff != s.affinity
	if p.textChanged {
		p.textRev++
	}
	return p
}

func (ec *editableCold) refreshControlledProjection(t *treeStore, n *RenderNode) {
	// A retried frame may skip reconcile after an unwind restored the protected
	// state, so the candidate state is settled here on every frame.
	ec.setObscured(t, n, ec.candidateObscured())
	prevText := ec.frameDocView().text
	ec.proj = ec.computeControlledProjection()
	// An idle Oracle replay must see the same empty projection as a committed frame.
	if ec.proj.kind == controlledProjNone {
		ec.proj = editableFrameProjection{}
	}
	viewChanged := prevText != ec.frameDocView().text
	if viewChanged || (ec.proj.changesText() && ec.layoutTextRev == ec.proj.textRev) {
		ec.clearLayoutCache()
		ec.resolved = false
		ec.resolvedSig = editableResolvedSig{}
	}
	switch {
	case ec.proj.changesText() || viewChanged:
		t.markEditableTextDirty(n)
	case ec.proj.changesSel():
		t.editableNeedsResolve = true
		t.markDirty(n, dirtyPaint)
	case ec.proj.breaksIME():
		t.imeNeedsResolve = true
		t.editableNeedsResolve = true
		t.markDirty(n, dirtyPaint)
	}
}

func (t *treeStore) markEditableTextDirty(n *RenderNode) {
	if t.layout != nil && n.layoutID != invalidLayoutID {
		t.layout.MarkDirty(n.layoutID)
	}
	t.editableNeedsResolve = true
	t.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
}

// The host index may still describe an earlier frame after an interrupted
// reconcile. Include overlay children even before their layer is published.
func (t *treeStore) walkLiveEditables(visit func(*editableCold, *treeStore, *RenderNode)) {
	var walk func(*RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		if ec := n.editableCold(); ec != nil {
			visit(ec, t, n)
		}
		for _, child := range n.children {
			walk(child)
		}
	}
	walk(t.rootNode())
	for _, id := range t.overlays {
		walk(t.arena.resolve(id))
	}
}

func (t *treeStore) visitEditableHosts(visit func(*editableCold, *treeStore, *RenderNode)) {
	for _, entry := range t.textFieldHosts {
		n := t.arena.resolve(entry.nodeID)
		if ec := n.editableCold(); ec != nil && n.flags&flagDead == 0 {
			visit(ec, t, n)
		}
	}
}

func (p *framePipeline) refreshEditableProjections() {
	if !p.hasEditableNodes() {
		return
	}
	if p.pendingBindingsSync {
		p.tree.walkLiveEditables((*editableCold).refreshControlledProjection)
	} else {
		p.tree.visitEditableHosts((*editableCold).refreshControlledProjection)
	}
}

func (p *framePipeline) clearEditableProjectionsOnUnwind() {
	t := p.tree
	t.walkLiveEditables((*editableCold).discardControlledProjection)
	t.visitEditableHosts((*editableCold).discardControlledProjection)
}

func (ec *editableCold) discardControlledProjection(t *treeStore, n *RenderNode) {
	ec.setObscured(t, n, ec.protectedObscured())
	if ec.proj.kind == controlledProjNone {
		return
	}
	changed := ec.proj.changesText()
	ec.proj = editableFrameProjection{}
	ec.clearLayoutCache()
	ec.resolved = false
	ec.resolvedSig = editableResolvedSig{}
	if changed {
		t.markEditableTextDirty(n)
	} else {
		t.editableNeedsResolve = true
		t.markDirty(n, dirtyPaint)
	}
}

func (p *framePipeline) commitEditableProjection(ec *editableCold, entry textFieldHostEntry, skipPaint bool) {
	proj, base := ec.proj, ec.strictBase
	ec.proj, ec.strictBase = editableFrameProjection{}, strictFrameBaseline{}
	state, w := ec.state, p.win
	var textMutated, selMutated bool
	if proj.needsStateCommit() {
		textMutated, selMutated = state.commitControlledProjection(proj, &base, entry.textSub, entry.selSub)
		rejected := proj.kind == controlledProjStrictRevert || (proj.kind == controlledProjStrictClear && proj.text == base.baseText)
		if rejected && w != nil {
			edit := &w.focus.activeEdit
			if edit.nodeID == entry.nodeID && edit.state == state {
				edit.editedSinceFocus = base.prevEditedSinceFocus
			}
		}
	}
	publishedSecureChanged := ec.publishedSecure != ec.declaredSecure
	ec.publishedSecure = ec.declaredSecure
	if w != nil && publishedSecureChanged {
		w.invalidateIMEForNodeConfigChange(p.tree, entry.nodeID)
	}
	staleNodeComp := w != nil && w.ime.comp.active && w.ime.comp.nodeID == entry.nodeID && w.ime.comp.statePtr != state
	if w != nil && (staleNodeComp || proj.breaksIME() || textMutated || selMutated) {
		w.syncIMEAfterControlledCommit(p.tree, entry.nodeID, state, textMutated, selMutated, proj.epochChanged, skipPaint)
	}
	ec.controlledTracked = ec.spec.Controlled.Mode != ControlledTextNone
	if ec.controlledTracked {
		ec.controlledState = state
		ec.lastControlled = ec.spec.Controlled
	} else {
		ec.controlledState = nil
		ec.lastControlled = ControlledText{}
	}
}
