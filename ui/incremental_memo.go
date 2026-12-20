package ui

import (
	"slices"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

// Element memos (D107). When a view renders again, a Div with an ID that
// equals the element which built a subtree of the presented frame, with the
// same inherited input and element states, shares that subtree instead of
// building it (as reused views do, D106). Only plain descriptions qualify:
// Divs, texts and icons without callbacks, state styles or control
// specifications, so building them calls no application code. Everything
// else build depends on is either in memoInput or read through
// builder.state, which records it in the open memos (or makes them unsafe).

// memoInput is what an element subtree inherits from outside it. Unlike a
// view's input it omits the parent's identity and the position: a memo's
// root has an ID, which alone determines the layout keys below it.
type memoInput struct {
	text                      textStyle
	layoutVersion             uint64
	ctx                       *buildContext
	flexDirection             uint8 // layout direction is inherited in text
	disabled, private, hidden bool
	fill, labelText           bool
	toolbarNoShrink           bool
	motionMode                platform.MotionMode
}

func (in memoInput) equal(other memoInput) bool {
	if in.layoutVersion != other.layoutVersion ||
		in.flexDirection != other.flexDirection ||
		in.disabled != other.disabled ||
		in.private != other.private ||
		in.hidden != other.hidden ||
		in.fill != other.fill ||
		in.labelText != other.labelText ||
		in.toolbarNoShrink != other.toolbarNoShrink ||
		in.motionMode != other.motionMode ||
		in.text != other.text {
		return false
	}
	return in.ctx.equal(other.ctx)
}

// elemMemo is kept on the build data of a memo's root node. It references no
// node, so it retains no frame. Unlike view builds, memos are not notified
// of changes: reuse compares the versions of the states read (D109).
//
// It keeps the latest element found equal to the subtree's description, and
// the memo's nodes keep none (D119): an equal Render output replaces it, so
// the outputs between the build and the latest one are not retained.
type elemMemo struct {
	in    memoInput
	reads []stateRead // direct reads only; inner memos own their reads
	check []viewState // verification snapshot of reads
	used  uint64      // last build pass that built or reused the subtree
	el    *DivElement // the description: equal to the build's element
	// output identifies the Render output el is from (viewEntry.output).
	output uint64
	// inner are the memos directly within, in tree order: the Divs with an
	// ID outside nested memos. A pass that reuses this memo does not visit
	// them, so renew moves them to the new output.
	inner []*elemMemo
}

// openMemo is a memo being built. On close it takes its direct reads from
// builder.memoDeps[deps:] and leaves one link in the enclosing memo.
// Anything that makes a memo unsafe makes all open memos unsafe.
type openMemo struct {
	deps, inner int
	safe        bool
	labelText   bool // inherited by this memo
}

// memoReady reports whether a Div with an ID being built can use a memo.
// Layers and components keep their own build paths; the verification
// reference builds everything.
func (b *builder) memoReady() bool {
	return len(b.viewBuilds) != 0 && b.tree == b.w.tree && b.layoutAnchor == nil &&
		b.layerKey == (layoutKey{}) && b.compDepth == 0 && !b.w.verifying()
}

func (b *builder) memoInput(parent *node, ts textStyle, disabled bool) memoInput {
	in := memoInput{
		text: ts, layoutVersion: b.w.layoutVersion, ctx: b.ctx, disabled: disabled,
		toolbarNoShrink: b.toolbarNoShrink, motionMode: b.motionMode,
	}
	if parent != nil {
		in.private, in.hidden = parent.private, parent.hidden
		in.flexDirection = uint8(parent.style.direction)
		in.fill = parent.up == nil || parent.fillChild
	}
	for p := parent; p != nil; p = b.f.parent(p) {
		if isLabelTextControlRole(p.role) {
			in.labelText = true
			return in
		}
		// Within a memo every named Div roots a memo. Its input already
		// accounts for all ancestors above it.
		if p.id != "" && len(b.memos) != 0 {
			in.labelText = b.memos[len(b.memos)-1].labelText
			break
		}
	}
	return in
}

// buildMemo builds a Div with an ID, reusing the presented frame's subtree
// when its memo matches.
func (b *builder) buildMemo(d *DivElement, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	// Inside an open memo the whole subtree is already known to qualify.
	// Elsewhere a Div that cannot root a memo cannot equal one either (see
	// sameElement): skip the input and the lookup.
	if len(b.memos) == 0 && !memoizable(d) {
		return b.buildDiv(d, parent, owner, scope, ts, disabled)
	}
	in := b.memoInput(parent, ts, disabled)
	if n, ok := b.reuseMemo(d, parent, owner, scope, in); ok {
		b.toolbarNoShrink = false
		return n
	}
	if len(b.memos) == 0 {
		b.memoDeps = b.w.memoDeps[:0]
		b.memoInner = b.w.memoInner[:0]
	}
	events := -1
	if p := b.w.verify; p != nil {
		events = len(p.events)
	}
	b.memos = append(b.memos, openMemo{deps: len(b.memoDeps), inner: len(b.memoInner), safe: true, labelText: in.labelText})
	// Like a view (D105), a memo's nodes get their own pages: a later
	// rebuild of the enclosing view must not leave them pinned by others.
	outer := b.nodes
	b.nodes = newMemoArena(memoNodes(d, true))
	n := b.buildDiv(d, parent, owner, scope, ts, disabled)
	b.nodes = outer
	m := b.memos[len(b.memos)-1]
	b.memos = b.memos[:len(b.memos)-1]
	inner := b.memoInner[m.inner:]
	if p := b.w.verify; p != nil && len(p.events) != events {
		m.safe = false // the verification reference must replay this build
	}
	reads := b.memoDeps[m.deps:]
	for _, r := range reads {
		if r.changed() {
			m.safe = false // changed after the build read it
			break
		}
	}
	var memo *elemMemo
	if n != nil && m.safe {
		memo = &elemMemo{in: in, reads: slices.Clone(reads), used: b.w.passSeq, el: d, output: b.elementOutput()}
		if len(inner) != 0 {
			memo.inner = slices.Clone(inner)
		}
		if b.w.verifyIncremental {
			memo.check = make([]viewState, len(memo.reads))
			for i, r := range memo.reads {
				memo.check[i] = b.w.viewState(r.id).consumed(r.fields)
			}
		}
		n.memo = memo
	}
	// An unsafe memo's enclosing ones are unsafe too: drop its inner memos.
	clear(reads)
	b.memoDeps = b.memoDeps[:m.deps]
	clear(inner)
	b.memoInner = b.memoInner[:m.inner]
	if len(b.memos) == 0 {
		b.w.memoDeps = b.memoDeps[:0] // reused by the next frame
		b.w.memoInner = b.memoInner
	} else if memo != nil {
		b.memoInner = append(b.memoInner, memo)
	} else {
		b.memos[len(b.memos)-1].safe = false
	}
	return n
}

// output identifies the Render output being built.
func (b *builder) output() uint64 {
	return b.viewBuilds[len(b.viewBuilds)-1].output
}

// reuseMemo shares the presented subtree built by an element equal to d, a
// memoizable Div. It reports false when d has to be built.
func (b *builder) reuseMemo(d *DivElement, parent *node, owner View, scope string, in memoInput) (*node, bool) {
	w := b.w
	if w.presented == nil || w.refAsk.pending() || strings.Contains(d.id, "/") {
		return nil, false
	}
	var buf [128]byte
	key := buf[:0]
	if scope != "" {
		key = append(append(key, scope...), '/')
	}
	key = append(key, d.id...)
	old := w.presented.byID.get(string(key))
	if old == nil || old.memo == nil || old.owner != owner {
		return nil, false
	}
	m := old.memo
	if m.used == w.passSeq || !m.in.equal(in) {
		return nil, false
	}
	out := b.elementOutput()
	if d == m.el {
		// Within one Render output the element is unchanged, as view builds
		// assume (D106). A later Render may return it changed in place.
		if m.output != out {
			return nil, false
		}
	} else if !sameElement(d, m.el) {
		return nil, false
	}
	if !b.memoReadsCurrent(m) {
		return nil, false
	}
	// A repaint fallback's prepared style (w.paintStyles) for a node below
	// equals its built style: memo nodes have no state styles, so there are
	// no callback values to replay either.
	n, ok := b.shareRoot(old, parent)
	if !ok {
		return nil, true
	}
	m.used = w.passSeq
	m.renew(d, out)
	w.reusedElems++
	// The reads' states are live: the memo is the presented frame's.
	b.restoreMemoReads(m, b.viewBuilds[len(b.viewBuilds)-1])
	if tx := w.activeFrameTx(); tx != nil && tx.passCount > 1 && len(tx.pendingStyleOps) != 0 {
		clearMemoPendingStyleWatches(n, tx)
	}
	if len(b.memos) != 0 {
		b.memoInner = append(b.memoInner, m)
	}
	return n, true
}

func (b *builder) memoReadsCurrent(m *elemMemo) bool {
	for _, r := range m.reads {
		if r.changed() {
			return false
		}
	}
	if b.w.verifyIncremental && !b.verifyMemoReads(m) {
		return false
	}
	for _, inner := range m.inner {
		if !b.memoReadsCurrent(inner) {
			return false
		}
	}
	return true
}

func (b *builder) restoreMemoReads(m *elemMemo, c *viewBuildCache) {
	tx := b.w.activeFrameTx()
	for _, r := range m.reads {
		b.w.seeState(r.id, r.st)
		// Memoized elements never use watchStyle (len(b.memos) != 0); drop any
		// watch left by an earlier pass in this buildFrame or a prior frame.
		if r.st.styleWatch != nil || (tx != nil && tx.passCount > 1 && len(tx.pendingStyleOps) != 0 && tx.hasPendingStyleWatch(r.id)) {
			b.unwatchStyle(r.id, r.st)
		}
		b.addRead(c, r)
	}
	for _, inner := range m.inner {
		b.restoreMemoReads(inner, c)
	}
}

func clearMemoPendingStyleWatches(n *node, tx *frameTx) {
	if n == nil {
		return
	}
	if n.id != "" {
		if nb, ok := tx.pendingStyleWatchOf(n.id); ok && nb != nil {
			tx.setPendingStyleWatch(n.id, nil, nil)
		}
	}
	for _, c := range n.children {
		clearMemoPendingStyleWatches(c, tx)
	}
}

// renew points m at el, an element of output out equal to m.el, and the
// memos within at el's matching descendants.
func (m *elemMemo) renew(el *DivElement, out uint64) {
	m.el, m.output = el, out
	if len(m.inner) != 0 {
		renewInner(m.inner, el, out)
	}
}

// renewInner renews the leading memos of inner, which follow the Divs with
// an ID within d's children in tree order, and returns the rest. Every such
// Div builds a nested memo (memoReady cannot change in a memo), and d equals
// the description they were built in, so their IDs match.
func renewInner(inner []*elemMemo, d *DivElement, out uint64) []*elemMemo {
	for _, c := range d.children {
		if len(inner) == 0 {
			break
		}
		if c, ok := c.(*DivElement); ok {
			switch {
			case c.id == "":
				inner = renewInner(inner, c, out)
			case inner[0].el.id == c.id:
				inner[0].renew(c, out)
				inner = inner[1:]
			}
		}
	}
	return inner
}

// verifyMemoReads checks that the states of a memo with unchanged versions
// are unchanged.
func (b *builder) verifyMemoReads(m *elemMemo) bool {
	for i, r := range m.reads {
		switch {
		case b.w.states[r.id] != r.st:
			b.errorf("internal: state %q read by a presented memo was replaced", r.id)
		case b.w.viewState(r.id).consumed(r.fields) != m.check[i]:
			b.errorf("internal: state %q changed without its setter", r.id)
		default:
			continue
		}
		return false
	}
	return true
}

// memoizable reports whether building el's subtree calls no application code
// and creates no state that a memo cannot record (see sameElement).
func memoizable(el Element) bool {
	switch e := el.(type) {
	case *DivElement:
		if !memoDiv(e) {
			return false
		}
		for _, c := range e.children {
			if !memoizable(c) {
				return false
			}
		}
		return true
	case *TextElement:
		return memoText(e)
	case *IconElement:
		return e.onError == nil && memoBase(&e.base) && !isAsyncSVGSource(e.source)
	}
	return false
}

// memoNodes counts the nodes el builds outside nested memos.
func memoNodes(el Element, root bool) int {
	d, ok := el.(*DivElement)
	if !ok {
		return 1
	}
	if !root && d.id != "" {
		return 0
	}
	count := 1
	for _, c := range d.children {
		count += memoNodes(c, false)
	}
	return count
}

// memoBase accepts motion elements: their build only reads their state
// (trackMotion), and motionPass finds and samples them in reused subtrees
// too (ADR-020).
func memoBase(e *base) bool {
	return noStateStyles(&e.st) && (e.sem == nil || e.sem.paint == nil && e.sem.textBind == nil)
}

func noStateStyles(s *stateStyles) bool {
	return len(s.hover) == 0 && len(s.active) == 0 && len(s.focus) == 0 && len(s.disabled) == 0 &&
		len(s.dragging) == 0 && len(s.dragOver) == 0
}

func memoDiv(d *DivElement) bool {
	if d.flags&divLocalChildren != 0 {
		return false
	}
	if d.style.elevationValue() != ElevationNone && d.style.set[0]&sTransition != 0 && d.style.transition > 0 {
		return false
	}
	return memoBase(&d.base) && d.onClick == nil && d.action == nil && len(d.handlers) == 0 &&
		d.onKeyDown == nil && d.recordKeys == nil && d.onDrag == nil && d.onDrop == nil &&
		d.onDragOver == nil && d.onDoubleClick == nil && d.onScroll == nil && d.onSizeChange == nil && d.slider == nil &&
		d.dragData == nil && d.extDnd == nil && d.defaults == nil && noStateStyles(&d.defStates) && d.toggle == nil &&
		d.tf == nil && d.list == nil && d.sel == nil && d.onContext == nil && d.menu == nil &&
		d.onMiddle == nil && d.canvas == nil && d.onPointerMove == nil && d.onPointerLeave == nil && d.onWheel == nil &&
		d.ind == nil && d.preset != divPresetSectionHeader && d.preset != divPresetListSectionHeader && d.preset != divPresetMenuSectionHeader
}

func memoText(t *TextElement) bool {
	if t.hasClick() || !memoBase(&t.base) {
		return false
	}
	for i := range t.spans {
		if s := &t.spans[i]; s.link != nil || s.linkCall != nil || s.href != "" {
			return false
		}
	}
	return true
}

// sameElement reports whether el, a new memoizable element, builds the same
// subtree as old, which built a memo. The same pointer does not count: an
// element changed in place since its build would compare equal to itself.
func sameElement(el, old Element) bool {
	switch e := el.(type) {
	case *DivElement:
		o, ok := old.(*DivElement)
		if !ok || e == o || !sameBase(&e.base, &o.base) || len(e.children) != len(o.children) ||
			e.selectRow != o.selectRow || e.stickBottom != o.stickBottom || e.expanded != o.expanded ||
			e.flags != o.flags || e.focusable != o.focusable || e.selected != o.selected ||
			e.modal != o.modal || e.checkState != o.checkState || e.tooltip != o.tooltip ||
			e.preset != o.preset || e.fillChild != o.fillChild || e.dialogButton != o.dialogButton ||
			e.presentational != o.presentational || e.transform != o.transform {
			return false
		}
		for i, c := range e.children {
			if !sameElement(c, o.children[i]) {
				return false
			}
		}
		return true
	case *TextElement:
		o, ok := old.(*TextElement)
		if !ok || e == o || !sameBase(&e.base, &o.base) || e.text != o.text ||
			e.selectable != o.selectable || len(e.spans) != len(o.spans) {
			return false
		}
		for i := range e.spans {
			if !sameSpan(&e.spans[i], &o.spans[i]) {
				return false
			}
		}
		return true
	case *IconElement:
		o, ok := old.(*IconElement)
		return ok && e != o && sameBase(&e.base, &o.base) &&
			e.source == o.source &&
			e.renderingMode == o.renderingMode &&
			e.hasRenderingMode == o.hasRenderingMode &&
			e.mirrorInRightToLeft == o.mirrorInRightToLeft
	}
	return false
}

// sameBase compares everything but the state styles, which memos exclude.
func sameBase(a, b *base) bool {
	return a.id == b.id && a.style == b.style && a.disabled == b.disabled && a.role == b.role &&
		a.label == b.label && a.hasLabel == b.hasLabel && a.focusesRow == b.focusesRow && a.private == b.private && a.ref == b.ref &&
		(a.sem == b.sem || a.sem != nil && b.sem != nil && *a.sem == *b.sem)
}

// sameSpan compares everything but the link fields, which memos exclude.
func sameSpan(a, b *TextSpan) bool {
	return a.text == b.text && a.weight == b.weight && a.family == b.family && a.color == b.color &&
		a.hasColor == b.hasColor && a.underline == b.underline && a.strike == b.strike &&
		a.italic == b.italic && a.size == b.size && a.lang == b.lang &&
		a.semanticRole == b.semanticRole && sameSpanExtra(a.extra, b.extra)
}

func sameSpanExtra(a, b *spanExtra) bool {
	return a == b || a != nil && b != nil && sameSpanBox(a.box, b.box)
}

func sameSpanBox(a, b *spanBox) bool {
	return a == b || a != nil && b != nil && *a == *b
}
