package ui

import (
	"encoding/binary"
	"hash/maphash"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

// SemNode is one node of a window's semantic tree, shared by Agents,
// accessibility and tests. A presented tree is read-only: later trees share
// its unchanged subtrees.
type SemNode = agent.Node

// Semantic trees are built incrementally (ADR-016 §4.9, stage 4). A node
// version keeps its semantic output (semOut): a node shared with the
// presented frame has the subtree and geometry it was computed with (see
// summarize), so its output is reused and consecutive trees share the
// semantic nodes of unchanged subtrees. The focus is the only input from
// outside the subtree; an output records the focus it depends on. Hashes are
// Merkle hashes kept with the nodes, so a frame hashes only the nodes it
// builds. When the window publishes accessibility, the builder makes each
// semantic node's platform node too, so consecutive accessibility trees share
// their unchanged subtrees like the semantic trees, and the platform can
// skip them (stage 4b).
//
// A plain scroll container's descendants have bounds in its content space
// (ADR-096): its semantic node keeps its children's output for its children
// slice (semKids), and its accessibility node carries the shift to its own
// space. So a scroll, which shares the children, builds the container's node
// without visiting them, and the platform translates the subtree.

// semOut is the semantic output of a node version: its semantic nodes, or its
// descendants' for an anonymous node. It is set once, when first computed
// (see semBuilder.out), and never changes.
type semOut struct {
	list []semEntry
	// focus is the key the output was computed for: the focused ID when
	// the node is on the focus path, else "" (any focus outside the
	// subtree gives the same output). An anonymous node shares the output
	// of its only child with semantic nodes, and with it the child's key:
	// "" when the path leaves through a child without semantic nodes, so
	// the output is recomputed on the path, though still the same.
	focus string
	// ax tells the entries have their accessibility nodes (semEntry.p).
	ax  bool
	one [1]semEntry // list's array for a single node
}

// semEntry is a semantic node, its accessibility node and the hashes of its
// subtree.
type semEntry struct {
	n   *agent.Node
	p   *platform.AXNode // when the builder builds accessibility nodes
	sem uint64           // content without bounds: the semantic revision
	ax  uint64           // content and bounds: accessibility is republished on change
}

type axSemanticFlags uint8

const (
	axHighlightableSuggestion axSemanticFlags = 1 << iota
	axGridView
	axEditable
	axMultiline
	axScroller
)

func (flags axSemanticFlags) apply(p *platform.AXNode) {
	p.HighlightableSuggestion = flags&axHighlightableSuggestion != 0
	p.GridView = flags&axGridView != 0
	p.Editable = flags&axEditable != 0
	p.Multiline = flags&axMultiline != 0
}

var (
	progressMin = 0.0
	progressMax = 1.0
)

// semNone is the output of a node without semantic nodes. It does not depend
// on focus.
var semNone = &semOut{}

// semSeed makes semantic hashes comparable across frames of this process.
var semSeed = maphash.MakeSeed()

// build returns the entry of f's semantic tree: the tree, its accessibility
// tree when s.ax, and its hashes. A builder can build again: it keeps its
// buffers, not their nodes.
func (s *semBuilder) build(f *frame, focus string) semEntry {
	if frameMetricsEnabled {
		f.metricCount(metricSemanticsBuilds, 1)
		f.metricCount(metricSemanticNodes, 1)
	}
	s.f = f
	s.popupHost, s.popupActiveID = nil, ""
	if f.paintDyn != nil && len(f.paintDyn.zeroOpacity) > 0 {
		hint := len(f.paintDyn.zeroOpacity) * 4
		for n := range f.paintDyn.zeroOpacity {
			s.markBypassPath(n, hint)
		}
	}
	focus = f.effectiveFocus(focus)
	s.focus = focus
	uncached := s.uncached
	if focus != "" {
		for n := f.byID.get(focus); n != nil; n = f.parent(n) {
			s.path = append(s.path, n)
		}
		slices.Reverse(s.path)
		if len(s.path) > 0 && s.path[0] != f.root {
			// Not reachable from the window: no output can be trusted to
			// record the focus.
			clear(s.path)
			s.path, s.uncached = s.path[:0], true // for this build
		} else {
			s.resolvePopupHost()
		}
	}
	root := &agent.Node{Role: string(RoleWindow), Bounds: [4]float32{0, 0, f.width, f.height}}
	s.children(f.root, 0)
	e := s.node(root, 0, "", 0)
	clear(s.stack[:s.high])
	clear(s.path)
	s.stack, s.path, s.uncached = s.stack[:0], s.path[:0], uncached
	s.f, s.states, s.popupHost, s.popupActiveID = nil, nil, nil, ""
	if len(s.bypassPath) > 0 {
		clear(s.bypassPath)
	}
	return e
}

// effectiveFocus projects the navigation stop onto the focused grid cell
// or the current row in a collection that navigates without selection.
func (f *frame) effectiveFocus(id string) string {
	if id != "" {
		if n := f.byID.get(id); n != nil && n.list != nil && (n.list.grid != nil || !n.list.selectable) {
			if item := focusedCursorID(n); item != "" {
				return item
			}
		}
	}
	return id
}

// markLabelText marks the whole control subtree, including any independent
// document or live content. Interpret those marks in the nearest scope.
type semLabelScope uint8

const (
	semLabelNone semLabelScope = iota
	semLabelControl
	semLabelBody
)

// semBuilder builds a semantic tree.
type semBuilder struct {
	f     *frame
	focus string
	// path is the focused node and its ancestors, the window first; empty
	// when no node has the focused ID.
	path []*node
	// uncached builds without reading or setting context-dependent outputs.
	uncached   bool
	labelScope semLabelScope
	// ax builds accessibility nodes too; an output without them is not
	// reused (nor replaced: outputs are written once).
	ax            bool
	bypassPath    map[*node]bool
	popupHost     *node
	popupActiveID string
	// stack holds the children of the semantic nodes being built; high is
	// its greatest length.
	stack []semEntry
	high  int
	buf   []byte // hash input
	// states holds the plain scroll containers' children outputs
	// (scrollerCache.sem); nil when they are not cached (the verifier's
	// reference builds).
	states map[string]*elemState
}

// semKids is a plain scroll container's children output (ADR-096): its
// children's semantic and accessibility nodes, shared read-only by the
// trees, and their digest, for its children slice and the focus key.
type semKids struct {
	children []*node
	focus    string
	built    bool // the fields are set (a zero semKids is none)
	ax       bool // axNodes are set
	nodes    []*agent.Node
	axNodes  []*platform.AXNode
	digest   semDigest
}

// semDigest stands for a plain scroll container's children in its hashes:
// their number and the hashes of their hashes.
type semDigest struct {
	count   int
	sem, ax uint64
}

// semScroll is what a plain scroll container's hashes cover instead of its
// children's hashes: their digest, and its shift (the ax hash only).
type semScroll struct {
	semDigest
	shift Point
}

// out returns n's semantic output; n is at depth below the window.
func (s *semBuilder) out(n *node, depth int) *semOut {
	key := ""
	if depth < len(s.path) && s.path[depth] == n {
		key = s.focus
	}
	o := n.sem
	bypass := len(s.bypassPath) > 0 && s.bypassPath[n]
	if o != nil && !s.uncached && !bypass && (o == semNone || o.focus == key && (o.ax || !s.ax)) {
		return o
	}
	r := s.compute(n, depth, key)
	if o == nil && !s.uncached && !bypass {
		// The first output of the version. Another one, for another
		// focus, is not kept: n may be shared with the presented frame.
		n.sem = r
	}
	return r
}

// children pushes the output of n's children, which are at depth+1. It
// returns the output of the only child with semantic nodes, or nil.
func (s *semBuilder) children(n *node, depth int) *semOut {
	var only *semOut
	several := false
	for _, c := range n.children {
		o := s.out(c, depth+1)
		if len(o.list) == 0 {
			continue
		}
		several = only != nil
		only = o
		s.stack = append(s.stack, o.list...)
	}
	s.high = max(s.high, len(s.stack))
	if several {
		return nil
	}
	return only
}

func (s *semBuilder) compute(n *node, depth int, key string) *semOut {
	if frameMetricsEnabled {
		n.metricCount(metricSemanticNodes, 1)
	}
	if n.isHidden() || s.f.opacityZero(n) || n.attrs != nil && n.attrs.exposure == semanticHidden {
		return semNone
	}
	start := len(s.stack)
	var sn *agent.Node
	var kids *semKids // a plain scroll container's children
	switch n.kind {
	case kindIcon:
		if sn = semIcon(n); sn == nil {
			return semNone
		}
	case kindImage:
		sn = &agent.Node{ID: n.id, Role: string(RoleImage), Label: n.label, Bounds: rectArray(n.bounds)}
	case kindText:
		clickable := n.hasTextClick()
		if n.labelText && s.labelScope != semLabelBody && !clickable {
			return semNone
		}
		role := n.role
		if role == RoleNone {
			role = RoleText
		}
		label, inline := projectTextSemantics(n, true)
		sn = &agent.Node{ID: n.id, Role: string(role), Label: label, InlineSemantics: inline, Bounds: rectArray(n.bounds)}
		if clickable || n.selectable {
			sn.Disabled, sn.Focused = n.disabled, n.id != "" && n.id == s.focus
		}
		if clickable {
			if !n.disabled {
				sn.Actions = []string{agent.OpActivate}
			}
			if n.expanded != 0 {
				open := n.expanded == 2
				sn.Expanded = &open
				if !n.disabled {
					sn.Actions = append(sn.Actions, agent.OpExpand, agent.OpCollapse)
				}
			}
		}
		if n.id != "" && (n.hasContextMenu() || n.hasBuiltinSelectableMenu()) {
			sn.Actions = append(sn.Actions, agent.OpContextMenu)
		}
		s.children(n, depth) // links
	default:
		spliced := n.role == RoleNone && (n.id == "" || n.attrs != nil && n.attrs.exposure == semanticChildrenOnly)
		scope, uncached := s.labelScope, s.uncached
		if isLabelTextControlRole(n.role) {
			s.labelScope = semLabelControl
		} else if scope == semLabelControl && semanticLabelBoundary(n) {
			// A memoized descendant can move across this boundary without
			// its labelText bit changing. Keep its cached label output intact.
			s.labelScope, s.uncached = semLabelBody, true
		}
		var only *semOut
		switch {
		case n.presentational:
		case n.plainScroller() && !spliced:
			kids = s.scrollKids(n, depth, key)
		default:
			only = s.children(n, depth)
		}
		s.labelScope, s.uncached = scope, uncached
		if spliced {
			return s.splice(n, start, key, only)
		}
		sn = s.control(n)
	}
	switch {
	case n.menuOpener == menuOpenerButton || (n.role == RoleMenuItem && n.expanded != 0) || n.kind == kindText && n.expanded != 0:
		sn.HasPopup = "menu"
	case n.sel != nil && n.expanded != 0:
		sn.HasPopup = "listbox"
	case (n.role == RoleColorWell || n.role == RoleDateRangeField) && n.expanded != 0:
		sn.HasPopup = "dialog"
	}
	if n.private {
		sn.Private = true
	}
	activeDescendant := ""
	if n.tf != nil && n.tf.combo != nil {
		activeDescendant = n.tf.combo.activeDescendant
	} else if sn.Focused && n.list != nil && !n.list.popupMode && n.list.grid == nil && n.list.selectable {
		activeDescendant = activeCollectionDescendant(n.list, s.stack[start:])
	}
	if activeDescendant == "" && s.popupHost == n && sn.Focused {
		activeDescendant = s.popupActiveID
	}
	o := &semOut{focus: key, ax: s.ax}
	var flags axSemanticFlags
	if a := n.attrs; a != nil {
		if a.suggestionFor != "" {
			flags |= axHighlightableSuggestion
		}
		if o := semOrientString(a.orientation); o != "" && sn.Orientation == "" {
			sn.Orientation = o
		}
		if dir := semSortDirectionString(a.sortDir); dir != "" && sn.SortDirection == "" {
			sn.SortDirection = dir
		}
		if l := semLiveString(a.live); l != "" && sn.Live == "" {
			sn.Live = l
		}
		if a.liveAtomic {
			sn.LiveAtomic = true
		}
	}
	sn.Live = effectiveLive(sn.Role, sn.Live)
	// Hash the platform-only role inputs even when the bridge is off.
	if n.list != nil && n.list.grid != nil || n.gridCell() {
		flags |= axGridView
	}
	if n.kind == kindTextField {
		if n.role == RoleComboBox {
			flags |= axEditable
		}
		if n.tf.multiline {
			flags |= axMultiline
		}
	}
	if kids != nil {
		o.one[0] = s.scrollNode(n, sn, kids, activeDescendant, flags)
	} else {
		o.one[0] = s.node(sn, start, activeDescendant, flags)
	}
	o.list = o.one[:]
	return o
}

// scrollKids returns the children output of the plain scroll container n,
// which is at depth with the focus key: the cached one when its children
// slice is the one it was built for (a scroll shares them, see summarize),
// else built from its children's outputs. The conditions are out's for each
// child: the children are the versions the cache was built from, so their
// outputs are the ones it holds.
func (s *semBuilder) scrollKids(n *node, depth int, key string) *semKids {
	var st *elemState
	if s.states != nil && !s.uncached && !s.bypassPath[n] {
		st = s.states[n.id]
	}
	if st != nil && st.scroller != nil {
		if k := &st.scroller.sem; k.built && sameSlice(k.children, n.children) && k.focus == key && (k.ax || !s.ax) {
			return k
		}
	}
	start := len(s.stack)
	s.children(n, depth)
	list := s.stack[start:]
	var k *semKids
	if st != nil {
		// Overwritten in place: the trees hold its slices, not it (D3592).
		k = &st.scrollerCache().sem
	} else {
		k = new(semKids)
	}
	*k = semKids{children: n.children, focus: key, built: true, ax: s.ax, digest: s.digest(list)}
	if len(list) > 0 {
		k.nodes = make([]*agent.Node, len(list))
		for i, e := range list {
			k.nodes[i] = e.n
		}
		if s.ax {
			k.axNodes = make([]*platform.AXNode, len(list))
			for i, e := range list {
				k.axNodes[i] = e.p
			}
		}
	}
	s.stack = s.stack[:start]
	return k
}

// digest returns the digest of the entries kids.
func (s *semBuilder) digest(kids []semEntry) semDigest {
	b := s.buf[:0]
	for _, k := range kids {
		b = binary.LittleEndian.AppendUint64(b, k.sem)
	}
	d := semDigest{count: len(kids), sem: maphash.Bytes(semSeed, b)}
	b = b[:0]
	for _, k := range kids {
		b = binary.LittleEndian.AppendUint64(b, k.ax)
	}
	d.ax = maphash.Bytes(semSeed, b)
	s.buf = b
	return d
}

// scrollNode completes sn, the node of the plain scroll container n, with
// its children's output k.
func (s *semBuilder) scrollNode(n *node, sn *agent.Node, k *semKids, activeDescendant string, flags axSemanticFlags) semEntry {
	sn.Children = k.nodes
	sc := semScroll{semDigest: k.digest, shift: n.scrollShift()}
	e := s.hash(sn, nil, activeDescendant, flags, &sc)
	if s.ax {
		e.p = axNode(sn, nil)
		e.p.Children = k.axNodes
		e.p.ActiveDescendantID = activeDescendant
		flags.apply(e.p)
		e.p.Scroller, e.p.ShiftX, e.p.ShiftY = true, sc.shift.X, sc.shift.Y
	}
	return e
}

// splice returns the output of an anonymous node: its children's, from
// stack[start:]. only is the output of the only child with semantic nodes,
// or nil.
func (s *semBuilder) splice(n *node, start int, key string, only *semOut) *semOut {
	kids := s.stack[start:]
	if len(kids) == 0 {
		return semNone
	}
	public := -1 // first node that is not private below a private n
	if n.private {
		public = slices.IndexFunc(kids, func(e semEntry) bool { return !e.n.Private })
	}
	if only != nil && public < 0 {
		s.stack = s.stack[:start]
		return only
	}
	list := slices.Clone(kids)
	s.stack = s.stack[:start]
	if public >= 0 {
		for i, e := range list[public:] {
			if !e.n.Private {
				// Private nodes have private descendants, so this is
				// not expected: their nodes are private already.
				c := *e.n
				c.Private = true
				ne := s.hashTree(&c, e.p)
				ne.p = e.p // accessibility does not show privacy
				list[public+i] = ne
			}
		}
	}
	return &semOut{list: list, focus: key, ax: s.ax}
}

// control returns the semantic node of an element with a role or ID.
func (s *semBuilder) control(n *node) *agent.Node {
	role := n.role
	if role == RoleNone {
		role = RoleGroup
	}
	sn := &agent.Node{
		ID:       n.id,
		Role:     string(role),
		Label:    n.label,
		Value:    n.value,
		Bounds:   rectArray(n.bounds),
		Disabled: n.disabled,
		Focused:  n.id != "" && n.id == s.focus,
		Selected: n.selected,
	}
	if !n.hasLabel && (role == RoleButton || role == RoleCheckbox || role == RoleRadio || role == RoleCell || role == RoleGridCell || role == RoleColumnHeader || role == RoleHeading || role == RoleTreeItem || role == RoleOption || role == RoleRow && n.attrs != nil && n.attrs.row) {
		// A label made of private text is private itself.
		sn.Label, sn.Private = s.collectText(n)
	}
	if n.sel != nil && n.sel.placeholder != "" && n.sel.placeholder != sn.Label {
		sn.Placeholder = n.sel.placeholder
	}
	if n.kind == kindTextField {
		if n.tf.secure {
			sn.Value, sn.Secure = "", true // for every session and accessibility
		}
		if n.tf.placeholder != sn.Label {
			sn.Placeholder = n.tf.placeholder
		}
		sn.ReadOnly = n.tf.readOnly
		if nf := n.tf.number; nf != nil {
			sn.Min, sn.Max = finiteNumber(nf.min), finiteNumber(nf.max)
			if !sn.Secure {
				sn.Value, sn.ValueText = nf.semanticValues(n.value)
			}
		}
	}
	if l := n.list; l != nil {
		sn.Count, sn.Multiselectable = new(l.count()), l.multi != nil
		if g := l.grid; g != nil {
			sn.RowCount, sn.ColumnCount = new(g.rowCount), new(g.columns)
		}
	}
	if a := n.attrs; a != nil {
		sn.Description, sn.Required, sn.Invalid, sn.Busy = a.description, a.required, a.invalid, a.busy
		sn.ReadOnly = sn.ReadOnly || a.semReadOnly
		if segment := a.dateSegment; segment != nil {
			sn.Value, sn.Min, sn.Max = a.value, &segment.lower, &segment.upper
		}
		if !sn.Secure && a.valueText != "" {
			sn.ValueText = a.valueText
		}
		sn.Disabled = sn.Disabled || a.unavailable
		if g := a.grid; g != nil {
			sn.RowCount, sn.ColumnCount, sn.RowIndex, sn.ColumnIndex = g.rowCount, g.columnCount, g.rowIndex, g.columnIndex
		}
		if role == RoleTreeGrid && a.multi {
			sn.Multiselectable = true
		}
		if a.row {
			i := a.index
			if a.hasSetIndex {
				i = a.setIndex
			}
			sn.Index, sn.Level = &i, a.level
		} else if a.hasSetIndex {
			sn.Index = new(a.setIndex)
		}
		if role == RoleHeading && a.headingLevel > 0 {
			sn.Level = int(a.headingLevel)
		}
		if a.hasSetCount && sn.Count == nil {
			sn.Count = new(a.setCount)
		}
		if l := a.collection; l != nil && l.grid != nil {
			if a.row {
				sn.RowIndex, sn.ColumnIndex = new(a.index/l.grid.columns), new(a.index%l.grid.columns)
			} else {
				sn.RowIndex = new(a.index)
			}
		}
	}
	// A tooltip names an element without a label (an icon button) and
	// describes one with a label, as HTML-AAM maps title.
	switch {
	case n.tooltip == "" || n.tooltip == sn.Label:
	case sn.Label == "":
		sn.Label = n.tooltip
	case sn.Description == "":
		sn.Description = n.tooltip
	}
	sn.Modal = n.modal
	if sp := n.slider; sp != nil {
		sn.Min = finiteNumber32(sp.min)
		if !sp.layoutMax {
			sn.Max = finiteNumber32(sp.max)
		}
	} else if role == RoleProgressBar && n.ind == nil {
		sn.Min, sn.Max = &progressMin, &progressMax
	}
	if n.checked >= 0 {
		v := n.checked == 1
		sn.Checked, sn.Mixed = &v, n.checked == 2
	}
	if n.expanded > 0 {
		v := n.expanded == 2
		sn.Expanded = &v
	}
	if n.id != "" && !n.disabled {
		if n.pressable() {
			sn.Actions = append(sn.Actions, agent.OpActivate)
		}
		if n.checked >= 0 && n.activatable() && !n.isBusy() {
			sn.Actions = append(sn.Actions, agent.OpToggle)
		}
		if n.semanticFocusable() {
			sn.Actions = append(sn.Actions, agent.OpFocus)
		}
		canSetValue := (n.kind == kindTextField && !n.tf.readOnly && (n.attrs == nil || n.attrs.dateSegment == nil) || n.sel != nil || n.slider != nil) &&
			(n.attrs == nil || !n.attrs.semReadOnly)
		if edit := n.valueActions(); edit != nil {
			canSetValue = edit.set != nil
		}
		if canSetValue {
			sn.Actions = append(sn.Actions, agent.OpSetValue)
		}
		if a := n.attrs; a != nil && a.row && a.selectable {
			sn.Actions = append(sn.Actions, agent.OpSelect)
			if a.multi {
				sn.Actions = append(sn.Actions, agent.OpDeselect)
			}
		}
		if n.expandable() {
			sn.Actions = append(sn.Actions, agent.OpExpand, agent.OpCollapse)
		}
		if n.hasContextMenu() {
			sn.Actions = append(sn.Actions, agent.OpContextMenu)
		}
		for _, h := range n.handlers {
			sn.Actions = append(sn.Actions, h.name)
		}
	} else if n.id != "" && n.hasContextMenu() {
		sn.Actions = append(sn.Actions, agent.OpContextMenu)
	}
	switch {
	case n.tf != nil && n.tf.combo != nil:
		options := n.tf.combo.options
		if n.role == RoleSearchBox && len(options) == 0 {
			sn.Options = []string{} // configured, with no current results
		} else if len(options) > 0 && (!n.disabled || n.role == RoleSearchBox) {
			sn.Options = options
		}
	case !n.disabled && n.sel != nil && len(n.sel.options) > 0 && (n.attrs == nil || !n.attrs.semReadOnly):
		sn.Options = n.sel.options
	}
	return sn
}

// finiteNumber returns a pointer to a copy of v, or nil for an infinite or
// NaN v, which JSON cannot carry.
func finiteNumber(v float64) *float64 {
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return nil
	}
	return &v
}

// finiteNumber32 is finiteNumber for a float32 bound, as the shortest
// decimal that reads back as v: 0.1, not 0.10000000149011612.
func finiteNumber32(v float32) *float64 {
	f, _ := strconv.ParseFloat(strconv.FormatFloat(float64(v), 'g', -1, 32), 64)
	return finiteNumber(f)
}

// node completes sn with the children in stack[start:], which it pops.
func (s *semBuilder) node(sn *agent.Node, start int, activeDescendant string, flags axSemanticFlags) semEntry {
	kids := s.stack[start:]
	if len(kids) > 0 {
		sn.Children = make([]*agent.Node, len(kids))
		for i, k := range kids {
			sn.Children[i] = k.n
		}
	}
	e := s.hash(sn, kids, activeDescendant, flags, nil)
	if s.ax {
		e.p = axNode(sn, kids)
		e.p.ActiveDescendantID = activeDescendant
		flags.apply(e.p)
	}
	s.stack = s.stack[:start]
	return e
}

// axNode returns the accessibility node of sn, whose children have the
// entries kids.
func axNode(sn *agent.Node, kids []semEntry) *platform.AXNode {
	ranged := (sn.Min != nil || sn.Max != nil || sn.Role == string(RoleSpinButton)) && sn.Role != string(RoleProgressBar)
	p := &platform.AXNode{
		ID: sn.ID, Role: sn.Role, Label: sn.Label, Value: sn.Value, ValueText: sn.ValueText, Min: sn.Min, Max: sn.Max,
		Description: sn.Description, Modal: sn.Modal, Placeholder: sn.Placeholder, Required: sn.Required,
		Invalid: sn.Invalid, Orientation: sn.Orientation, SortDirection: sn.SortDirection, Live: effectiveLive(sn.Role, sn.Live),
		LiveAtomic: sn.LiveAtomic,
		X:          sn.Bounds[0], Y: sn.Bounds[1], W: sn.Bounds[2], H: sn.Bounds[3],
		Checked: -1, Disabled: sn.Disabled, ReadOnly: sn.ReadOnly, Busy: sn.Busy, Focused: sn.Focused, Selected: sn.Selected, Secure: sn.Secure,
		Actions:  axActions(sn.Actions, ranged),
		HasPopup: sn.HasPopup, Expanded: sn.Expanded, Level: sn.Level, Index: sn.Index, Count: sn.Count,
		RowCount: sn.RowCount, ColumnCount: sn.ColumnCount, RowIndex: sn.RowIndex, ColumnIndex: sn.ColumnIndex,
		Multiselectable: sn.Multiselectable,
	}
	if sn.Checked != nil {
		switch {
		case sn.Mixed:
			p.Checked = 2
		case *sn.Checked:
			p.Checked = 1
		default:
			p.Checked = 0
		}
	}
	if len(kids) > 0 {
		p.Children = make([]*platform.AXNode, len(kids))
		for i, k := range kids {
			p.Children[i] = k.p
		}
	}
	return p
}

// axActionOps are the semantic actions platforms perform, in the order
// control adds them, and axActionNames their accessibility names.
// axActionSets holds their subsequences, shared read-only by the nodes,
// indexed by the bits of the actions they have; the bit after theirs adds
// axAdjustNames.
var (
	axActionOps   = [...]string{agent.OpActivate, agent.OpToggle, agent.OpFocus, agent.OpSetValue, agent.OpSelect, agent.OpDeselect, agent.OpExpand, agent.OpCollapse}
	axActionNames = [...]string{"press", agent.OpToggle, agent.OpFocus, agent.OpSetValue, agent.OpSelect, agent.OpDeselect, agent.OpExpand, agent.OpCollapse}
	axActionSets  [2 << len(axActionOps)][]string
)

// axAdjustNames are the actions that step a range control that takes
// set_value, as its arrow keys do.
var axAdjustNames = [...]string{"increment", "decrement"}

var (
	axSetValueBit = 1 << slices.Index(axActionOps[:], agent.OpSetValue)
	axAdjustBit   = 1 << len(axActionOps)
)

func init() {
	for m := range axActionSets {
		for i, a := range axActionNames {
			if m&(1<<i) != 0 {
				axActionSets[m] = append(axActionSets[m], a)
			}
		}
		if m&axAdjustBit != 0 {
			axActionSets[m] = append(axActionSets[m], axAdjustNames[:]...)
		}
	}
}

// axActions returns the accessibility actions for the semantic actions acts
// of a node, a range control if ranged.
func axActions(acts []string, ranged bool) []string {
	m, last := 0, -1
	for _, a := range acts {
		i := slices.Index(axActionOps[:], a)
		if i < 0 {
			continue
		}
		if i <= last {
			// Not in control's order, or twice (a handler named like
			// an action): spelled out.
			var out []string
			for _, a := range acts {
				if i := slices.Index(axActionOps[:], a); i >= 0 {
					out = append(out, axActionNames[i])
				}
			}
			if ranged && slices.Contains(acts, agent.OpSetValue) {
				out = append(out, axAdjustNames[:]...)
			}
			return out
		}
		m |= 1 << i
		last = i
	}
	if ranged && m&axSetValueBit != 0 {
		m |= axAdjustBit
	}
	return axActionSets[m]
}

// hashTree hashes the subtree of n.
func (s *semBuilder) hashTree(n *agent.Node, ax *platform.AXNode) semEntry {
	kids := make([]semEntry, len(n.Children))
	for i, c := range n.Children {
		var child *platform.AXNode
		if ax != nil {
			child = ax.Children[i]
		}
		kids[i] = s.hashTree(c, child)
	}
	activeDescendant := ""
	var flags axSemanticFlags
	if ax != nil {
		activeDescendant = ax.ActiveDescendantID
		if ax.HighlightableSuggestion {
			flags |= axHighlightableSuggestion
		}
		if ax.GridView {
			flags |= axGridView
		}
		if ax.Editable {
			flags |= axEditable
		}
		if ax.Multiline {
			flags |= axMultiline
		}
	}
	var sc *semScroll
	if ax != nil && ax.Scroller {
		sc = &semScroll{semDigest: s.digest(kids), shift: Point{ax.ShiftX, ax.ShiftY}}
	} else if u := s.scroller(n); u != nil {
		sc = &semScroll{semDigest: s.digest(kids), shift: u.scrollShift()}
	}
	return s.hash(n, kids, activeDescendant, flags, sc)
}

// scroller returns the plain scroll container whose semantic node is n, or
// nil.
func (s *semBuilder) scroller(n *agent.Node) *node {
	if n.ID == "" {
		return nil
	}
	if u := s.f.byID.get(n.ID); u != nil && u.plainScroller() && string(u.role) == n.Role {
		return u
	}
	return nil
}

// hash returns the entry of n, whose children have the entries kids. The sem
// hash covers the shared content, InlineSemantics and child sem hashes (without
// bounds). The ax hash covers the shared content, bounds, child ax hashes and
// accessibility-only properties (without InlineSemantics). A plain scroll
// container's hashes cover sc instead of its children's (kids is then unused).
func (s *semBuilder) hash(n *agent.Node, kids []semEntry, activeDescendant string, axFlags axSemanticFlags, sc *semScroll) semEntry {
	b := appendStr(s.buf[:0], n.ID)
	b = appendStr(b, n.Role)
	b = appendStr(b, n.Label)
	b = appendStr(b, n.Value)
	b = appendStr(b, n.ValueText)
	b = appendStr(b, n.Description)
	b = appendStr(b, n.Placeholder)
	b = appendStr(b, n.HasPopup)
	b = appendStr(b, n.Orientation)
	b = appendStr(b, n.SortDirection)
	b = appendStr(b, n.Live)
	for _, v := range [...]*float64{n.Min, n.Max} {
		if v == nil {
			b = append(b, 0)
		} else {
			b = binary.LittleEndian.AppendUint64(append(b, 1), math.Float64bits(*v))
		}
	}
	flags := byte(0)
	if n.Checked != nil {
		flags |= 1
		if *n.Checked {
			flags |= 2
		}
	}
	if n.Disabled {
		flags |= 4
	}
	if n.Focused {
		flags |= 8
	}
	if n.Selected {
		flags |= 16
	}
	if n.Expanded != nil {
		flags |= 32
		if *n.Expanded {
			flags |= 64
		}
	}
	if n.Secure {
		flags |= 128
	}
	more := byte(0)
	if n.Private {
		more |= 1
	}
	if n.Modal {
		more |= 2
	}
	if n.Mixed {
		more |= 4
	}
	if n.ReadOnly {
		more |= 8
	}
	if n.Required {
		more |= 16
	}
	if n.Invalid {
		more |= 32
	}
	if n.Multiselectable {
		more |= 64
	}
	if n.Options != nil && len(n.Options) == 0 {
		more |= 128
	}
	extra := byte(0)
	if n.Busy {
		extra |= 1
	}
	if n.LiveAtomic {
		extra |= 2
	}
	b = append(b, flags, more, extra)
	b = binary.AppendUvarint(b, uint64(n.Level))
	for _, v := range [...]*int{n.Index, n.Count, n.RowCount, n.ColumnCount, n.RowIndex, n.ColumnIndex} {
		if v == nil {
			b = append(b, 0)
		} else {
			b = binary.AppendVarint(append(b, 1), int64(*v))
		}
	}
	b = binary.AppendUvarint(b, uint64(len(n.Actions)))
	for _, v := range n.Actions {
		b = appendStr(b, v)
	}
	b = binary.AppendUvarint(b, uint64(len(n.Options)))
	for _, v := range n.Options {
		b = appendStr(b, v)
	}
	common := maphash.Bytes(semSeed, b)

	b = binary.LittleEndian.AppendUint64(b[:0], common)
	b = binary.AppendUvarint(b, uint64(len(n.InlineSemantics)))
	for _, sp := range n.InlineSemantics {
		b = binary.AppendVarint(b, int64(sp.Start))
		b = binary.AppendVarint(b, int64(sp.End))
		b = appendStr(b, sp.Role)
	}
	if sc != nil {
		b = binary.AppendUvarint(b, uint64(sc.count))
		b = binary.LittleEndian.AppendUint64(b, sc.sem)
	} else {
		b = binary.AppendUvarint(b, uint64(len(kids)))
		for _, k := range kids {
			b = binary.LittleEndian.AppendUint64(b, k.sem)
		}
	}
	e := semEntry{n: n, sem: maphash.Bytes(semSeed, b)}

	b = binary.LittleEndian.AppendUint64(b[:0], common)
	for _, v := range n.Bounds {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
	}
	if sc != nil {
		axFlags |= axScroller
		b = binary.AppendUvarint(b, uint64(sc.count))
		b = binary.LittleEndian.AppendUint64(b, sc.ax)
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(sc.shift.X))
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(sc.shift.Y))
	} else {
		b = binary.AppendUvarint(b, uint64(len(kids)))
		for _, k := range kids {
			b = binary.LittleEndian.AppendUint64(b, k.ax)
		}
	}
	b = appendStr(b, activeDescendant)
	b = append(b, byte(axFlags))
	e.ax = maphash.Bytes(semSeed, b)
	s.buf = b
	return e
}

func appendStr(b []byte, v string) []byte {
	return append(binary.AppendUvarint(b, uint64(len(v))), v...)
}

// publicSem returns the semantic tree for Agent sessions below Sensitive:
// Private nodes keep role, ID, bounds, states and actions but lose label,
// inline semantics, value (with its range and localized text), description,
// placeholder and options. It is built on first use and shared while the frame
// is presented.
func (f *frame) publicSem() *agent.Node {
	if !f.private {
		return f.windowSem()
	}
	if f.semPublic == nil {
		f.semPublic = redactSem(f.windowSem())
	}
	return f.semPublic
}

// windowSem returns the semantic tree with bounds in window coordinates:
// f.sem has a plain scroll container's descendants in its content space
// (ADR-096). It is built on first use and shared while the frame is
// presented; it shares f.sem's subtrees outside the scroll containers.
func (f *frame) windowSem() *agent.Node {
	if f.semWindow == nil && f.sem != nil {
		f.semWindow = f.shiftSem(f.sem, Point{})
	}
	return f.semWindow
}

// shiftSem returns n, whose bounds are in a space that d maps to the
// window's, with its subtree's bounds in window coordinates.
func (f *frame) shiftSem(n *agent.Node, d Point) *agent.Node {
	kd := d
	if n.ID != "" {
		if u := f.byID.get(n.ID); u != nil && u.plainScroller() && string(u.role) == n.Role {
			kd = d.add(u.scrollShift())
		}
	}
	var kids []*agent.Node
	for i, c := range n.Children {
		w := f.shiftSem(c, kd)
		if w != c && kids == nil {
			kids = make([]*agent.Node, len(n.Children))
			copy(kids, n.Children[:i])
		}
		if kids != nil {
			kids[i] = w
		}
	}
	if d == (Point{}) && kids == nil {
		return n
	}
	c := *n
	c.Bounds[0] += d.X
	c.Bounds[1] += d.Y
	if kids != nil {
		c.Children = kids
	}
	return &c
}

func redactSem(n *agent.Node) *agent.Node {
	c := *n
	if c.Private {
		c.Label, c.Value, c.ValueText, c.Description, c.Placeholder = "", "", "", "", ""
		c.Min, c.Max, c.Options, c.InlineSemantics = nil, nil, nil, nil
	} else if c.Role == string(RoleWebView) {
		c.Value = ""
	}
	c.Children = make([]*agent.Node, len(n.Children))
	for i, k := range n.Children {
		c.Children[i] = redactSem(k)
	}
	return &c
}

// activeCollectionDescendant returns the ID of the realized row that carries
// the keyboard cursor (or sole selection before any cursor move) in a focused
// selectable collection.
func activeCollectionDescendant(l *listSpec, kids []semEntry) string {
	target := l.selected
	if l.multi != nil {
		target = l.cursorRow
	}
	if target >= 0 && target < l.n {
		if l.tree != nil && l.tree.gridRows {
			wantID := joinID(l.id, l.key(target))
			for _, k := range kids {
				if k.n.ID == wantID {
					return k.n.ID
				}
			}
			return ""
		}
		want := l.itemIndex(target)
		if want < 0 {
			return ""
		}
		for _, k := range kids {
			if k.n.Index != nil && *k.n.Index == want {
				return k.n.ID
			}
		}
		return ""
	}
	if l.multi == nil || l.multi.s.cursor != "" {
		return ""
	}
	sole := ""
	for _, k := range kids {
		if !k.n.Selected || k.n.Index == nil || k.n.ID == "" {
			continue
		}
		if sole != "" {
			return ""
		}
		sole = k.n.ID
	}
	return sole
}

func (s *semBuilder) markBypassPath(n *node, hint int) {
	if s.bypassPath == nil {
		s.bypassPath = make(map[*node]bool, max(4, hint))
	}
	for p := n; p != nil && !s.bypassPath[p]; p = s.f.parent(p) {
		s.bypassPath[p] = true
	}
}

func (f *frame) semanticNodeVisible(n *node) bool {
	return n != nil && !n.isHidden() && !f.opacityZero(n) && (n.attrs == nil || n.attrs.exposure != semanticHidden)
}

func (s *semBuilder) resolvePopupHost() {
	f := s.f
	if len(s.path) == 0 || len(f.root.children) <= 1 {
		return
	}
	focusNode := s.path[len(s.path)-1]
	if f.blocked(focusNode) {
		return
	}
	for i := len(f.root.children) - 1; i >= 1; i-- {
		layer := f.root.children[i]
		if !f.semanticNodeVisible(layer) || layer.layer == nil || layer.layer.passThrough ||
			(f.blocked(layer) && !f.contains(layer, f.modal)) {
			continue
		}
		if activeID := f.matchPopupListActiveID(layer, layer, focusNode); activeID != "" {
			s.popupHost, s.popupActiveID = focusNode, activeID
			s.markBypassPath(focusNode, len(s.path))
			return
		}
	}
}

func (f *frame) matchPopupListActiveID(layer, n, focusNode *node) string {
	if !f.semanticNodeVisible(n) || n.presentational || (n != layer && n.layer != nil) {
		return ""
	}
	if l := n.list; l != nil && l.popupMode && !f.blocked(n) && f.popupListOwnedBy(layer, n, focusNode, false) {
		if id := f.popupListActiveID(n); id != "" {
			return id
		}
	}
	for _, c := range n.children {
		if id := f.matchPopupListActiveID(layer, c, focusNode); id != "" {
			return id
		}
	}
	return ""
}

func (f *frame) popupListActiveID(listNode *node) string {
	l := listNode.list
	if l == nil || !l.popupMode || l.grid != nil || (!l.selectable && l.selected < 0 && (l.popup == nil || !l.popup.hasActiveRow)) || len(listNode.children) == 0 {
		return ""
	}
	rows := listNode.children[0].children
	target, explicit := l.activeDescendantRow()
	if !explicit {
		target = l.selected
		if l.multi != nil {
			target = l.cursorRow
		}
	}
	if target >= 0 {
		for _, rn := range rows {
			if !f.semanticNodeVisible(rn) || rn.attrs == nil || !rn.attrs.row {
				continue
			}
			if rn.attrs.index == target {
				return rn.id
			}
		}
		return ""
	}
	if explicit || l.multi == nil || l.multi.s.cursor != "" {
		return ""
	}
	sole := ""
	for _, rn := range rows {
		if !f.semanticNodeVisible(rn) || rn.attrs == nil || !rn.attrs.row || !rn.selected || rn.id == "" {
			continue
		}
		if sole != "" {
			return ""
		}
		sole = rn.id
	}
	return sole
}

// projectTextSemantics resolves n's semantic text and, when wantInline is true
// and !n.hasLabel, the UTF-8 byte ranges for spans carrying a valid SpanRole.
// Shared by case kindText and collectText so stage 3a AlternativeText
// overrides flow through one projection seam.
func projectTextSemantics(n *node, wantInline bool) (string, []agent.InlineSemanticSpan) {
	if n.hasLabel {
		return n.label, nil
	}
	label := n.text
	if !wantInline || len(n.spans) == 0 || label == "" {
		return label, nil
	}
	var inline []agent.InlineSemanticSpan
	off := 0
	for i := range n.spans {
		sp := &n.spans[i]
		seg := sp.semanticText()
		if len(seg) == 0 {
			continue
		}
		if !utf8.ValidString(seg) {
			break
		}
		start, end := off, off+len(seg)
		off = end
		role := spanRoleString(sp.semanticRole)
		if role == "" || end > len(label) {
			continue
		}
		if validUTF8Range(label, start, end) {
			inline = append(inline, agent.InlineSemanticSpan{
				Start: start,
				End:   end,
				Role:  role,
			})
		}
	}
	if len(inline) == 0 {
		return label, nil
	}
	return label, inline
}

func validUTF8Range(s string, start, end int) bool {
	if start < 0 || end <= start || end > len(s) {
		return false
	}
	if start > 0 && !utf8.RuneStart(s[start]) {
		return false
	}
	if end < len(s) && !utf8.RuneStart(s[end]) {
		return false
	}
	return utf8.ValidString(s[start:end])
}

// semanticLabelBoundary reports whether n owns its text independently of an
// enclosing label. An anonymous, roleless Div cannot host a live region.
func semanticLabelBoundary(n *node) bool {
	switch n.role {
	case RoleDocument, RoleArticle, RoleParagraph, RoleBlockquote, RoleListItem, RoleCode, RoleStatus, RoleAlert:
		return true
	case RoleList:
		if n.list == nil {
			return true
		}
	}
	return n.attrs != nil && n.attrs.live != semanticLiveUnset &&
		(n.role != RoleNone || n.id != "" && n.attrs.exposure != semanticChildrenOnly)
}

// collectText joins the visible text in n's subtree and reports whether any of
// it is private.
func (s *semBuilder) collectText(n *node) (string, bool) {
	var first string
	var parts []string
	private := false
	loadingButton := n.role == RoleButton && n.isBusy()
	var walk func(*node, bool)
	walk = func(c *node, parentIsLoadingButton bool) {
		// A loading button fades its direct presentational content wrapper to
		// opacity 0 beneath the spinner; keep collecting visible text inside it
		// while still skipping nodes hidden by the caller.
		skipOpacity := s.f.opacityZero(c) && !(parentIsLoadingButton && c.presentational)
		if c != n && (c.isHidden() || skipOpacity || c.attrs != nil && c.attrs.exposure == semanticHidden || semanticLabelBoundary(c)) {
			return
		}
		var label string
		if c.kind == kindText {
			label, _ = projectTextSemantics(c, false)
			if c.hasLabel || label != "" {
				private = private || c.private
			}
		}
		if label != "" {
			switch {
			case parts != nil:
				parts = append(parts, label)
			case first == "":
				first = label
			default:
				parts = []string{first, label}
			}
		}
		childParentLoading := c == n && loadingButton
		for _, k := range c.children {
			walk(k, childParentLoading)
		}
	}
	walk(n, false)
	if parts != nil {
		return strings.Join(parts, " "), private
	}
	return first, private
}

func rectArray(r Rect) [4]float32 { return [4]float32{r.X, r.Y, r.Width, r.Height} }
