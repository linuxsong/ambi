package ui

import (
	"fmt"
	"slices"
)

// fieldBoundary identifies one enclosing View or component boundary around a
// text input so controlled rejection checks can inspect the entire enclosing
// chain from the innermost Bind / Observe / component up to the owning View.
type fieldBoundary struct {
	owner View
	comp  Element // nil for a View boundary; non-nil for a component boundary
}

// fieldBuildScratch holds reusable build-pass stacks for text field boundary
// tracking and frame-end reconciliation on windowRuntime, keeping builder
// compact and avoiding per-frame slice allocations on steady frames.
type fieldBuildScratch struct {
	boundaries     []fieldBoundary
	fieldNodes     []*node
	boundaryCache  []fieldBoundary // immutable snapshot of boundaries; cleared on stack mutations
	inDynamicLower bool
}

func (s *fieldBuildScratch) reset() {
	clear(s.boundaries)
	clear(s.fieldNodes)
	s.boundaries = s.boundaries[:0]
	s.fieldNodes = s.fieldNodes[:0]
	s.boundaryCache = nil
	s.inDynamicLower = false
}

func (s *fieldBuildScratch) snapshotBoundaries() []fieldBoundary {
	if len(s.boundaries) == 0 {
		return nil
	}
	if s.boundaryCache == nil {
		s.boundaryCache = slices.Clone(s.boundaries)
	}
	return s.boundaryCache
}

func isSingleOwnerBoundary(boundaries []fieldBoundary, owner View) bool {
	return owner != nil && len(boundaries) == 1 && boundaries[0].comp == nil && boundaries[0].owner == owner
}

type layerBoundaryState struct {
	prevBoundaries []fieldBoundary
	prevDyn        bool
	restoredSlice  bool
}

// fieldBinding is the local observation component boundary owned by a text
// input configured with Bind(*Value[string]). Reading the bound Value inside
// Build anchors subscriptions to this field rather than its enclosing View.
type fieldBinding struct {
	el   boundTextField
	bind *Value[string]
}

func (*fieldBinding) isElement() {}
func (*fieldBinding) component() {}

func (fb *fieldBinding) Build(cx *Cx) Element {
	val := fb.bind.Get(cx)
	return &resolvedFieldEl{el: fb.el, value: val, bind: fb.bind}
}

// resolvedFieldEl carries the resolved string value from fieldBinding without
// mutating the immutable element description returned by Render.
type resolvedFieldEl struct {
	el    boundTextField
	value string
	bind  *Value[string]
}

func (*resolvedFieldEl) isElement() {}

// boundTextField is implemented by the five string-editing controls that
// support Bind(*Value[string]).
type boundTextField interface {
	Element
	fieldBind() *fieldBinding
	initialText() string
	fieldKindName() string
	baseRef() *base
	lowerResolved(b *builder, scope, value string, bind *Value[string]) *DivElement
}

func fieldWhere(scope, kind string, b *base) string {
	what := kind
	switch {
	case b != nil && b.id != "":
		what = fmt.Sprintf("%s %q", kind, b.id)
	case b != nil && b.label != "":
		what = fmt.Sprintf("%s %q", kind, b.label)
	}
	if scope == "" {
		return what + " at the root"
	}
	return fmt.Sprintf("%s under %q", what, scope)
}

func (b *builder) buildBoundTextField(e boundTextField, parent *node, owner View, scope string, ts textStyle, disabled bool) (*node, bool) {
	fb := e.fieldBind()
	if fb == nil || fb.bind == nil {
		return nil, false
	}
	if e.initialText() != "" {
		b.errorf("%s cannot set both initial text and Bind(Value[string])", fieldWhere(scope, e.fieldKindName(), e.baseRef()))
		return nil, true
	}
	return b.buildComponent(fb, parent, owner, scope, ts, disabled), true
}

func (b *builder) buildResolvedField(e *resolvedFieldEl, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	d := e.el.lowerResolved(b, scope, e.value, e.bind)
	if d == nil {
		return nil
	}
	return b.buildDiv(d, parent, owner, scope, ts, disabled)
}

func (b *builder) fieldScratch() *fieldBuildScratch {
	if b.fields == nil {
		b.fields = &b.w.fieldScratch
	}
	return b.fields
}

func (b *builder) dynamicLower() bool {
	return b.fields != nil && b.fields.inDynamicLower
}

func (b *builder) setDynamicLower(v bool) bool {
	if !v && b.fields == nil {
		return false
	}
	s := b.fieldScratch()
	prev := s.inDynamicLower
	s.inDynamicLower = v
	return prev
}

func (b *builder) pushBoundary(owner View, comp Element) {
	s := b.fieldScratch()
	s.boundaries = append(s.boundaries, fieldBoundary{owner: owner, comp: comp})
	s.boundaryCache = nil
}

func (b *builder) popBoundary() {
	s := b.fields
	if s == nil || len(s.boundaries) == 0 {
		return
	}
	last := len(s.boundaries) - 1
	s.boundaries[last] = fieldBoundary{}
	s.boundaries = s.boundaries[:last]
	s.boundaryCache = nil
}

func (b *builder) enqueueLayer(l deferredLayer, captureBoundaries bool) {
	if l.ctx == nil {
		l.ctx = b.ctx
	}
	if l.theme == nil {
		l.theme = b.th
	}
	if l.declOutput < b.enclosingOutput {
		l.declOutput = b.enclosingOutput
	}
	if l.declOutput < b.componentOutputID {
		l.declOutput = b.componentOutputID
	}
	l.declLocalGen = b.localCallbackGen
	l.declInLocal = b.inLocalCallback
	if len(b.viewBuilds) != 0 {
		if out := b.output(); out > l.declOutput {
			l.declOutput = out
		}
	}
	if captureBoundaries {
		if s := b.fields; s != nil {
			if !isSingleOwnerBoundary(s.boundaries, l.owner) {
				l.boundaries = s.snapshotBoundaries()
			}
			l.inDynamicLower = s.inDynamicLower
		}
	}
	b.layers = append(b.layers, l)
}

// deferLayer queues l with b.fields boundary snapshot, auto-capturing nil
// l.ctx/l.theme while preserving explicit non-nil overrides.
func (b *builder) deferLayer(l deferredLayer) { b.enqueueLayer(l, true) }

// deferFrameworkLayer queues a pure framework layer without b.fields boundary
// cloning, auto-capturing nil l.ctx/l.theme while preserving explicit overrides.
func (b *builder) deferFrameworkLayer(l deferredLayer) { b.enqueueLayer(l, false) }

// dropDeferredLayer removes an unused deferredLayer placeholder (e.g. a closed
// toolbar overflow slot) while keeping b.layers mutations centralized.
func (b *builder) dropDeferredLayer(slot int) {
	b.layers = slices.Delete(b.layers, slot, slot+1)
}

func (b *builder) enterLayerBoundaries(l deferredLayer) layerBoundaryState {
	if len(l.boundaries) == 0 && l.owner == nil && !l.inDynamicLower && b.fields == nil {
		return layerBoundaryState{}
	}
	s := b.fieldScratch()
	st := layerBoundaryState{prevDyn: s.inDynamicLower}
	if len(s.boundaries) > 0 {
		st.prevBoundaries = s.boundaries
		st.restoredSlice = true
		s.boundaries = nil
	}
	switch {
	case len(l.boundaries) > 0:
		s.boundaries = append(s.boundaries[:0], l.boundaries...)
		s.boundaryCache = l.boundaries
	case l.owner != nil:
		s.boundaries = append(s.boundaries[:0], fieldBoundary{owner: l.owner})
		s.boundaryCache = nil
	default:
		s.boundaries = s.boundaries[:0]
		s.boundaryCache = nil
	}
	s.inDynamicLower = l.inDynamicLower
	return st
}

func (b *builder) leaveLayerBoundaries(st layerBoundaryState) {
	s := b.fields
	if s == nil {
		return
	}
	if st.restoredSlice {
		s.boundaries = st.prevBoundaries
	} else {
		clear(s.boundaries)
		s.boundaries = s.boundaries[:0]
	}
	s.boundaryCache = nil
	s.inDynamicLower = st.prevDyn
}

// fieldPropEpoch hashes the current output generations of every enclosing View
// and component boundary (plus the frame generation when lowered dynamically)
// so syncEditWithNode can distinguish a freshly re-rendered controlled prop
// from a cached element tree rebuilt due to unrelated UI state.
func (b *builder) fieldPropEpoch(dynamic bool) uint64 {
	h := uint64(14695981039346656037)
	mix := func(v uint64) {
		h ^= v
		h *= 1099511628211
	}
	if s := b.fields; s != nil {
		for _, fb := range s.boundaries {
			e := b.w.views[fb.owner]
			if e == nil {
				continue
			}
			if fb.comp == nil {
				mix(e.output)
				continue
			}
			if r, ok := e.comps[fb.comp]; ok {
				mix(r.output)
			}
		}
	}
	if dynamic {
		mix(b.w.gen + 1)
	}
	return h
}

// syncFieldEdits reconciles every mounted text field that already has an
// editState before painting, covering focused, unfocused, off-screen and
// hidden-window fields identically in incremental and verification builds.
func (b *builder) syncFieldEdits() {
	if b.fields == nil {
		return
	}
	for _, n := range b.fields.fieldNodes {
		if st := b.w.states[n.id]; st != nil && st.edit != nil {
			b.w.syncEditWithNode(n, st.edit)
		}
	}
}

// fieldBoundaryDirty reports whether any boundary along the chain enclosing
// field n (from the innermost Bind / Observe / component up to the owning and
// ancestor Views) is dirty and will re-execute Render/Build on the next frame.
// When no boundary is dirty yet but lazy Derived sources are queued, it first
// stabilizes those derived values so Derived-driven fields neither falsely
// roll back before recomputation nor stick when a Derived cuts off equally.
func (w *windowRuntime) fieldBoundaryDirty(n *node) bool {
	if w.fieldBoundaryMarkedDirty(n) {
		return true
	}
	if w.app != nil && w.app.values.hasPendingDerived() {
		w.stabilizeDerived()
		return w.fieldBoundaryMarkedDirty(n)
	}
	return false
}

func (w *windowRuntime) fieldBoundaryMarkedDirty(n *node) bool {
	if n == nil || n.tf == nil {
		return false
	}
	if n.tf.dynamicValue && w.needsFrame && !w.paintOnly && !w.animOnly {
		return true
	}
	for i := len(n.tf.boundaries) - 1; i >= 0; i-- {
		fb := n.tf.boundaries[i]
		e := w.views[fb.owner]
		if e == nil {
			continue
		}
		if fb.comp == nil {
			if e.dirty {
				return true
			}
			continue
		}
		if r, ok := e.comps[fb.comp]; ok && r.dirty {
			return true
		}
	}
	if len(n.tf.boundaries) == 0 && n.owner != nil {
		if e := w.views[n.owner]; e != nil && e.dirty {
			return true
		}
	}
	return false
}

// resolvedFieldText computes the text value a focused field will display once
// reconciled, without mutating editState during build or layout measurement.
func (w *windowRuntime) resolvedFieldText(n *node) string {
	if n == nil {
		return ""
	}
	if n.tf != nil && n.tf.number != nil && n.tf.number.state != nil {
		return n.tf.number.state.text
	}
	if n.tf != nil && n.tf.bind != nil {
		return n.tf.bind.value
	}
	if st := w.states[n.id]; st != nil && st.edit != nil && w.focus == n.id {
		ed := st.edit
		prop := n.value
		if prop == ed.text {
			return ed.text
		}
		if prop != ed.lastProp {
			return prop
		}
		if n.tf != nil && n.tf.propEpoch != ed.lastPropEpoch {
			return prop
		}
		return ed.text
	}
	return n.value
}

// A presented node may still carry the previous render's value after Set.
// Stamp our own write before OnChange so a query inside the callback can
// read the tentative edit without prematurely discarding its rollback.
type editBinding struct {
	value   *Value[string]
	version uint64
}

func (ed *editState) writeBinding(v *Value[string], next string) {
	if v == nil {
		return
	}
	v.Set(next)
	if ed != nil {
		ed.binding = editBinding{v, v.source.version}
	}
}

// syncEditWithNode uses the live value for Bind. A plain controlled prop
// can only confirm rejection after its enclosing boundary has rebuilt.
func (w *windowRuntime) syncEditWithNode(n *node, ed *editState) {
	if n == nil || n.tf == nil || ed == nil {
		return
	}
	if n.tf.readOnly || n.disabled {
		w.discardFieldPreedit(n)
	} else if w.composing && w.focus == n.id && !n.tf.multiline {
		if pre := sanitizeSingleLine(w.preedit); pre != w.preedit {
			w.preeditCaret = len(sanitizeSingleLine(w.preedit[:w.preeditCaret]))
			w.preedit = pre
			w.compRevision++
		}
	}
	prop, epoch := n.value, n.tf.propEpoch
	if v := n.tf.bind; v != nil {
		revision := editBinding{v, v.source.version}
		ed.lastPropEpoch = epoch
		if ed.binding != revision {
			ed.binding = revision
			w.reconcileEdit(n, ed, v.value)
		}
		return
	}
	ed.binding = editBinding{}
	if nf := n.tf.number; nf != nil {
		if nf.state != nil {
			prop = nf.state.text
		}
		if ed.lastProp != prop {
			w.discardFieldPreedit(n)
			ed.reset(prop)
		}
	} else if prop == ed.text || prop != ed.lastProp || epoch != ed.lastPropEpoch {
		w.reconcileEdit(n, ed, prop)
	}
	ed.lastPropEpoch = epoch
}

// Acceptance keeps history. A rejection restores the exact pre-edit state,
// while an external replacement (including formatting) starts fresh.
func (w *windowRuntime) reconcileEdit(n *node, ed *editState, prop string) {
	if prop == ed.text {
		ed.lastProp = prop
		ed.clearPending()
		return
	}
	w.discardFieldPreedit(n)
	if isEditor(n) {
		w.closeCompletion(n, ed)
	}
	if !ed.rollbackPending(prop) {
		ed.reset(prop)
	}
	ed.lastProp = prop
}
