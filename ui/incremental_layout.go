package ui

import (
	"math"
	"strconv"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/text"
)

// layoutKey separates full IDs from positional paths so an application's ID
// containing '#' cannot collide with an anonymous descendant's position.
type layoutKey struct {
	id, path string
}

// Layout style and child handles are compared exactly by Tree's setters.
// This signature covers the inputs read by the measurement leaves.
type measureSignature struct {
	kind           nodeKind
	multiline      bool
	scale          float32
	ts             textStyle
	text           string
	runs           *[]text.Run // Immutable resolved runs, absent for ordinary text.
	textScale      float32
	rows, maxRows  int
	imageW, imageH int
}

// A nil header means no row measurement has been requested. A measured
// editor may have an empty list; its next decoration change still matters.
func (s measureSignature) equal(other measureSignature) bool {
	if s.runs != other.runs {
		if s.runs == nil || other.runs == nil || !runsEqual(*s.runs, *other.runs) {
			return false
		}
		s.runs = other.runs
	}
	return s == other
}

type layoutEnvironment struct {
	width, height, scale float32
	textScale            float32
	theme                Theme
	fonts                *text.FontSystem
	fontGen              uint64
}

func (w *windowRuntime) prepareLayout() {
	var fontGen uint64
	if w.app.fonts != nil {
		fontGen = w.app.fonts.Generation()
	}
	var rootTheme Theme
	if w.app.theme != nil {
		switch {
		case w.slots != nil && *w.app.theme == w.layoutEnv.theme:
			rootTheme = w.layoutEnv.theme
		case *w.app.theme == lightThemeSnap:
			rootTheme = lightThemeSnap
		case *w.app.theme == darkThemeSnap:
			rootTheme = darkThemeSnap
		default:
			rootTheme = normalizeThemeValue(*w.app.theme)
		}
	} else {
		rootTheme = lightThemeSnap
	}
	env := layoutEnvironment{w.width, w.height, w.scale, w.app.effectiveLayoutTextScale(), rootTheme, w.app.fonts, fontGen}
	if w.tree == nil {
		w.tree = layout.NewTree()
	}
	if w.verifying() {
		w.tree.Reset()
		return
	}
	if w.slots == nil {
		w.slots = make(map[layoutKey]*nodeSlot)
		w.layoutStale = true
	}
	if w.layoutStale || env != w.layoutEnv {
		// Slots keep their identity: the presented frame resolves parents
		// through them until the next commit. Their layout nodes are gone.
		w.layoutVersion++
		w.resetLayoutTrees()
		w.layoutEnv, w.layoutStale = env, false
	}
}

func (w *windowRuntime) resetLayoutTrees() {
	if w.tree != nil {
		w.tree.Reset()
	}
	if w.layerTree != nil {
		w.layerTree.Reset()
	}
	for _, s := range w.slots {
		s.tree, s.build, s.sig = nil, nil, measureSignature{}
	}
}

// refreshLayout reconnects a reused build result to its stable layout slot.
// kidsChanged reports that a child's layout handle changed.
func (b *builder) refreshLayout(n *node, kidsChanged bool) {
	// Cache eligibility guarantees identical construction inputs and topology,
	// and a slot last set from the same construction data has the same style,
	// children and measurement. Editors are excluded from this reuse path. Image
	// pixels can change without Render, so images compare live dimensions below.
	if slot := n.slot; !kidsChanged && (n.kind != kindImage || n.sourceImage) && slot.tree == b.tree && slot.lid == n.lid &&
		slot.build == n.nodeBuild {
		return
	}
	style := toLayoutStyle(&n.style, n.ts.layoutDirection)
	if n.toolbarOverflow != 0 {
		style.ToolbarOverflow = true
		style.ToolbarAlwaysShowOverflow = n.toolbarOverflow == 2
	}
	var leaf layout.Leaf
	var children []layout.NodeID
	switch n.kind {
	case kindText:
		leaf = b.textLeaf(n)
	case kindTextField:
		if n.role != RoleSearchBox {
			leaf = b.fieldLeaf(n)
		}
	case kindImage:
		leaf = b.imageLayout(n, &style)
	case kindIcon:
		leaf = iconMeasure{size: n.ts.size}
	}
	if leaf == nil {
		children = make([]layout.NodeID, len(n.children))
		for i, c := range n.children {
			children[i] = c.lid
		}
	}
	n.lid = b.layoutNode(n, style, leaf, children...)
}

// layoutIdentity is n's slot key; n must be bound (see slotOf) unless it
// has an ID.
func (n *node) layoutIdentity() layoutKey {
	if n.slot != nil {
		return n.slot.key
	}
	return layoutKey{id: n.id}
}

// slotKey is the key of a node born in this pass. An anonymous node's key is
// its position in its parent: bind it before it is appended.
func (b *builder) slotKey(n *node) layoutKey {
	switch {
	case n.id != "":
		return layoutKey{id: n.id}
	case n.up == nil:
		return layoutKey{path: "window"}
	}
	p := n.up.key
	kind := n.kind
	if n.sourceImage {
		kind = kindImage // a resource image keeps its slot across branch changes
	}
	if b.slotLogicalParent != nil && b.f.parent(n) == b.slotLogicalParent {
		if b.slotRowPrefix != "" {
			return layoutKey{id: p.id, path: p.path + b.slotRowPrefix + ":" + strconv.Itoa(int(kind))}
		}
		return layoutKey{id: p.id, path: p.path + "#c" + strconv.Itoa(b.slotLogicalIndex) + ":" + strconv.Itoa(int(kind))}
	}
	return layoutKey{id: p.id, path: p.path + "#" + strconv.Itoa(len(b.f.parent(n).children)) + ":" + strconv.Itoa(int(kind))}
}

func (b *builder) measurementSignature(n *node, leaf layout.Leaf) measureSignature {
	s := measureSignature{kind: n.kind}
	switch n.kind {
	case kindText, kindTextField:
		s.ts, s.scale, s.textScale = n.ts, b.scale, n.ts.effectiveScale(b.effectiveTextScale())
		// Color and alignment only affect placement within the measured box.
		s.ts.color, s.ts.align = Color{}, 0
		if n.kind == kindText {
			s.text = n.text
			if l, ok := leaf.(*textLeaf); ok {
				s.runs = l.runs
			}
		} else {
			s.multiline, s.rows = n.tf.multiline, n.tf.rows
			// The leaf has already excluded hidden and fixed-height editors.
			// Search boxes are containers and have no field leaf.
			if field, ok := leaf.(*fieldLeaf); ok && field.editor != nil {
				ed := field.editor
				s.text, s.maxRows = ed.value, ed.maxRows
				s.runs = ed.runs
			}
		}
	case kindImage:
		if m, ok := leaf.(imageMeasure); ok {
			s.imageW, s.imageH = m.rawW, m.rawH
		} else {
			s.imageW, s.imageH = n.img.Size()
		}
		s.scale = n.imageScale
	case kindIcon:
		s.ts.size = n.ts.size
	}
	return s
}

func (b *builder) layoutNode(n *node, style layout.Style, leaf layout.Leaf, children ...layout.NodeID) layout.NodeID {
	if n.style.set[0]&(sMaxW|sMaxH) != 0 {
		if n.style.maxW.kind == lenPx && math.IsInf(float64(n.style.maxW.v), 1) {
			b.errorf("MaxWidth is not finite (got +Inf); use MaxWidthNone() to remove the limit")
		}
		if n.style.maxH.kind == lenPx && math.IsInf(float64(n.style.maxH.v), 1) {
			b.errorf("MaxHeight is not finite (got +Inf); use MaxHeightNone() to remove the limit")
		}
	}
	if n.style.set[1]&sGridBits != 0 {
		b.validateGridStyle(n)
	}
	// The oracle always uses fresh trees, including each layer root.
	if b.w.verifying() {
		if leaf != nil {
			return b.tree.NewLeaf(style, leaf)
		}
		return b.tree.NewNode(style, children...)
	}
	slot, sig := b.slotOf(n), b.measurementSignature(n, leaf)
	if field, ok := leaf.(*fieldLeaf); ok && field.editor != nil && field.editor.value != "" {
		// Compare scalar inputs now, and defer decoration callbacks until
		// construction succeeds. Preserve the previous question meanwhile.
		if slot.tree == b.tree && slot.sig.maxRows != 0 {
			sig.runs = slot.sig.runs
		}
		b.editorMeasures = append(b.editorMeasures, pendingEditorMeasure{slot, field.editor})
	}
	if slot.tree != b.tree {
		// New, moved between the main and layer trees, or reset.
		if slot.tree != nil {
			slot.tree.Remove(slot.lid)
		}
		slot.lid, slot.tree, slot.sig = b.tree.NewNode(style), b.tree, sig
	} else {
		if b.inToolbarItem && n.up != nil && b.f.parent(n).toolbarOverflow != 0 {
			b.tree.SetToolbarItemStyle(slot.lid, style)
		} else {
			b.tree.SetStyle(slot.lid, style)
		}
		if !slot.sig.equal(sig) {
			b.tree.MarkDirty(slot.lid)
			slot.sig = sig
		} else {
			// Keep the same backing storage as the refreshed leaf.
			slot.sig.runs = sig.runs
		}
	}
	slot.build = n.nodeBuild
	b.tree.SetChildren(slot.lid, children...)
	b.tree.SetLeaf(slot.lid, leaf)
	return slot.lid
}

type pendingEditorMeasure struct {
	slot  *nodeSlot
	input *editorRowMeasurement
}

// computeLayout checks the row inputs that the tree may reuse. A new
// dependency is recorded only if layout actually asks for the row count.
func (b *builder) computeLayout(root layout.NodeID, avail layout.Size[layout.AvailableSpace]) error {
	opts := layout.Options{RoundingScale: b.scale}
	for _, m := range b.editorMeasures {
		reuse := b.tree.PrepareLeafReuse(m.slot.lid, root, avail, opts, len(b.editorMeasures) == 1)
		if old := m.slot.sig.runs; reuse && old != nil {
			m.input.resolve()
			if !runsEqual(*old, *m.input.runs) {
				b.tree.MarkDirty(m.slot.lid)
			}
		}
	}
	err := b.tree.Compute(root, avail, opts)
	for _, m := range b.editorMeasures {
		m.slot.sig.runs = m.input.runs
	}
	clear(b.editorMeasures)
	b.editorMeasures = b.editorMeasures[:0]
	return err
}
