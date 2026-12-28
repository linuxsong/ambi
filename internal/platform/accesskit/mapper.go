package accesskit

import (
	"maps"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

const rootID = 1

type treeUpdate struct {
	root, focus uint64
	nodes       []node
}

type node struct {
	id               uint64
	role             role
	bounds           rect
	activeDescendant uint64 // AccessKit projects focus to a table row or an editable field's suggestion
	labelledBy       []uint64
	describedBy      []uint64
	children         []uint64
	actions          []action

	label, description, value, placeholder             string
	hasEditorValue                                     bool // publish even an empty editor value
	disabled, busy, readOnly, modal, required, invalid bool
	multiselectable, gridView                          bool
	live                                               *live
	liveAtomic                                         bool
	orientation                                        *orientation
	sortDirection                                      *sortDirection
	selected, expanded                                 *bool
	hasPopup                                           *popupKind
	toggled                                            *uint8
	numericValue, minNumericValue, maxNumericValue     *float64
	level                                              int
	positionInSet, setSize                             *int

	table     *tableProperties
	text      *textRun
	selection *textSelection

	// shift is a scroll container's transform: it maps the content space,
	// which its descendants and its own bounds are in, to its parent's
	// (ADR-096).
	shift    [2]float64
	scroller bool
}

// These properties describe positions and dimensions in tables and grids.
type tableProperties struct {
	rowCount, columnCount, rowIndex, columnIndex *int
}

type tablePosition struct {
	row, column *int
}

func (p *tableProperties) samePosition(position tablePosition) bool {
	if p == nil || p.columnIndex == nil {
		return position.column == nil
	}
	return sameOptional(p.rowIndex, position.row) && sameOptional(p.columnIndex, position.column)
}

func sameTable(a, b *tableProperties) bool {
	return a == b || a != nil && b != nil && sameOptional(a.rowCount, b.rowCount) &&
		sameOptional(a.columnCount, b.columnCount) && sameOptional(a.rowIndex, b.rowIndex) &&
		sameOptional(a.columnIndex, b.columnIndex)
}

func sameNode(a, b node) bool {
	return a.role == b.role && a.bounds == b.bounds && sameTable(a.table, b.table) && a.activeDescendant == b.activeDescendant &&
		slices.Equal(a.labelledBy, b.labelledBy) && slices.Equal(a.describedBy, b.describedBy) &&
		sameSlice(a.children, b.children) && slices.Equal(a.actions, b.actions) &&
		a.label == b.label && a.description == b.description && a.value == b.value && a.hasEditorValue == b.hasEditorValue &&
		a.placeholder == b.placeholder && a.disabled == b.disabled && a.busy == b.busy &&
		a.readOnly == b.readOnly && a.modal == b.modal && a.required == b.required && a.invalid == b.invalid &&
		a.multiselectable == b.multiselectable && a.gridView == b.gridView &&
		sameOptional(a.live, b.live) && a.liveAtomic == b.liveAtomic &&
		sameOptional(a.orientation, b.orientation) && sameOptional(a.sortDirection, b.sortDirection) &&
		sameOptional(a.selected, b.selected) && sameOptional(a.expanded, b.expanded) && sameOptional(a.hasPopup, b.hasPopup) &&
		sameOptional(a.toggled, b.toggled) && sameOptional(a.numericValue, b.numericValue) &&
		sameOptional(a.minNumericValue, b.minNumericValue) && sameOptional(a.maxNumericValue, b.maxNumericValue) &&
		a.level == b.level && sameOptional(a.positionInSet, b.positionInSet) && sameOptional(a.setSize, b.setSize) &&
		a.shift == b.shift && a.scroller == b.scroller
}

func sameOptional[T comparable](a, b *T) bool {
	return a == b || a != nil && b != nil && *a == *b
}

type rect struct{ left, top, right, bottom float64 }

func bounds(x, y, width, height float32) rect {
	left, top := float64(x), float64(y)
	right, bottom := left+max(0, float64(width)), top+max(0, float64(height))
	for _, v := range [...]float64{left, top, right, bottom} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return rect{}
		}
	}
	return rect{left, top, right, bottom}
}

func (r rect) overlaps(clip rect) bool {
	return r.left < clip.right && r.right > clip.left && r.top < clip.bottom && r.bottom > clip.top
}

func (r rect) translated(dx, dy float64) rect {
	return rect{r.left + dx, r.top + dy, r.right + dx, r.bottom + dy}
}

// edges returns r's start and end along axis: 0 is x, 1 is y.
func (r rect) edges(axis int) (float64, float64) {
	if axis == 0 {
		return r.left, r.right
	}
	return r.top, r.bottom
}

func (r rect) clipped(clip rect) rect {
	return rect{
		min(clip.right, max(clip.left, r.left)),
		min(clip.bottom, max(clip.top, r.top)),
		min(clip.right, max(clip.left, r.right)),
		min(clip.bottom, max(clip.top, r.bottom)),
	}
}

// nodeKey identifies unkeyed labels by their parent's AccessKit ID and
// child index, in a separate namespace from explicit semantic IDs.
type nodeKey struct {
	id     string
	parent uint64
	index  int
}

type collectionContext struct {
	role     role
	headers  *tableHeaders
	gridView bool
}

type tableHeaders struct {
	indices map[*platform.AXNode]int
}

func (h *tableHeaders) rowIndex(row *platform.AXNode) *int {
	if h != nil {
		if index, ok := h.indices[row]; ok {
			return new(index)
		}
	}
	if row.Index == nil || *row.Index < 0 {
		return nil
	}
	if h != nil {
		return new(len(h.indices) + *row.Index)
	}
	return row.Index
}

type entry struct {
	key           nodeKey
	source        *platform.AXNode
	node          node
	generation    uint64
	collection    collectionContext
	focus         uint64
	scroll        *scrollEntry // a scroll container's; nil for other nodes
	relTargetKeys []nodeKey
	relLabelNames []string
}

type relIndex struct {
	hosts         map[uint64]*entry               // active relation hosts
	targetToHosts map[nodeKey]map[uint64]struct{} // reverse index: declared target key -> host IDs
	lastResolved  int                             // hosts resolved in last updateTree (telemetry)
}

// relFrameState lives strictly on the updateTree stack frame (zero cross-frame state).
type relFrameState struct {
	visitedHosts []uint64
	dirtyTargets map[nodeKey]struct{}
}

func (rf *relFrameState) markDirtyTarget(key nodeKey) {
	if rf.dirtyTargets == nil {
		rf.dirtyTargets = make(map[nodeKey]struct{})
	}
	rf.dirtyTargets[key] = struct{}{}
}

// scrollEntry is what a scroll container's edge-only visit needs (ADR-096):
// the clip its children were last visited with, in its content space, the
// focus they contain, and whether their bounds are sorted along each axis.
type scrollEntry struct {
	clip   rect
	focus  uint64
	sorted [2]bool
}

// mapper tracks the state of a single active tree. AXNode versions are
// immutable, and the UI shares unchanged subtrees between frames (D117).
type mapper struct {
	byKey      map[nodeKey]*entry
	byID       map[uint64]*entry
	next       uint64
	generation uint64
	editor     editorState
	textFields map[uint64]*mappedEditor // Unix only, tracked with the semantic entries
	content    int                      // the scroll containers being visited
	lastFocus  uint64
	announce   announceSlot
	rel        relIndex
}

type announceStep struct {
	msg       string
	assertive bool
	clear     bool
}

type announceSlot struct {
	id           uint64
	attached     bool
	publishedMsg string
	queue        []announceStep
}

func (m *mapper) enqueueAnnouncement(message string, assertive bool) {
	if message == "" {
		return
	}
	var tail string
	if n := len(m.announce.queue); n > 0 {
		last := m.announce.queue[n-1]
		if !last.clear {
			tail = last.msg
		}
	} else if m.announce.attached {
		tail = m.announce.publishedMsg
	}
	if tail == message {
		m.announce.queue = append(m.announce.queue, announceStep{clear: true})
	}
	m.announce.queue = append(m.announce.queue, announceStep{msg: message, assertive: assertive})
}

func (m *mapper) hasPendingAnnouncement() bool {
	return len(m.announce.queue) > 0
}

func (m *mapper) popAnnouncementStep() (announceStep, bool) {
	if len(m.announce.queue) == 0 {
		return announceStep{}, false
	}
	step := m.announce.queue[0]
	m.announce.queue[0] = announceStep{}
	m.announce.queue = m.announce.queue[1:]
	if len(m.announce.queue) == 0 {
		m.announce.queue = nil
	}
	return step, true
}

func (s *announceSlot) node(step announceStep) node {
	if step.clear {
		return node{id: s.id, role: roleStatus, live: liveValues["off"]}
	}
	l := liveValues["polite"]
	if step.assertive {
		l = liveValues["assertive"]
	}
	return node{id: s.id, role: roleStatus, label: step.msg, live: l}
}

type announcePlan struct {
	hasStep      bool
	step         announceStep
	slotID       uint64
	allocateSlot bool
	attachRoot   bool
}

func findNodeIndex(nodes []node, id uint64) int {
	for i := range nodes {
		if nodes[i].id == id {
			return i
		}
	}
	return -1
}

func (m *mapper) peekAnnounceSlot(base treeUpdate) (treeUpdate, announcePlan) {
	hasStep := len(m.announce.queue) > 0
	if !hasStep && m.announce.id == 0 {
		return base, announcePlan{}
	}
	if !hasStep && m.announce.attached && findNodeIndex(base.nodes, rootID) < 0 {
		return base, announcePlan{}
	}
	plan := announcePlan{
		hasStep: hasStep,
		slotID:  m.announce.id,
	}
	preview := base
	preview.nodes = slices.Clone(base.nodes)
	if hasStep {
		plan.step = m.announce.queue[0]
		if plan.slotID == 0 {
			plan.slotID = m.next + 1
			plan.allocateSlot = true
		}
		slot := announceSlot{id: plan.slotID}
		preview.nodes = append(preview.nodes, slot.node(plan.step))
	}
	if plan.slotID == 0 {
		return preview, plan
	}
	if rootIdx := findNodeIndex(preview.nodes, rootID); rootIdx >= 0 {
		if !slices.Contains(preview.nodes[rootIdx].children, plan.slotID) {
			preview.nodes[rootIdx].children = append(slices.Clone(preview.nodes[rootIdx].children), plan.slotID)
		}
		plan.attachRoot = true
		return preview, plan
	}
	if !m.announce.attached {
		if rootEntry := m.byID[rootID]; rootEntry != nil {
			rootNode := rootEntry.node
			rootNode.children = append(slices.Clone(rootNode.children), plan.slotID)
			preview.nodes = append(preview.nodes, rootNode)
			plan.attachRoot = true
		}
	}
	return preview, plan
}

func (m *mapper) commitAnnounceSlot(plan announcePlan) {
	if plan.hasStep {
		m.popAnnouncementStep()
		if plan.allocateSlot {
			m.announce.id = m.allocate()
		}
		if plan.step.clear {
			m.announce.publishedMsg = ""
		} else {
			m.announce.publishedMsg = plan.step.msg
		}
	}
	if plan.attachRoot {
		m.announce.attached = true
	}
}

func (m *mapper) applyAnnounceSlot(result *treeUpdate) {
	preview, plan := m.peekAnnounceSlot(*result)
	m.commitAnnounceSlot(plan)
	*result = preview
}

func (m *mapper) previewSlotOnlyUpdate() (treeUpdate, announcePlan) {
	focus := m.lastFocus
	if focus == 0 {
		focus = rootID
	}
	return m.peekAnnounceSlot(treeUpdate{focus: focus})
}

func (m *mapper) slotOnlyUpdate() treeUpdate {
	preview, plan := m.previewSlotOnlyUpdate()
	m.commitAnnounceSlot(plan)
	return preview
}

var emptyRoot = platform.AXNode{Role: "window", Checked: -1}

func (m *mapper) update(root *platform.AXNode, textLines func(string) (platform.AccessibleText, bool)) treeUpdate {
	result := m.updateTree(root, false, true)
	m.updateFocusedText(textLines, &result)
	return result
}

// updateWindows maps the tree for Windows UIA, where Role::Label derives its
// UIA Name from Node::value as on Unix AT-SPI (D1653, D2201).
func (m *mapper) updateWindows(root *platform.AXNode, textLines func(string) (platform.AccessibleText, bool)) treeUpdate {
	result := m.updateTree(root, true, true)
	m.updateFocusedText(textLines, &result)
	return result
}

func (m *mapper) updateFocusedText(textLines func(string) (platform.AccessibleText, bool), result *treeUpdate) {
	field := m.byID[result.focus]
	var snapshot platform.AccessibleText
	if textLines != nil && isTextInput(field.source.Role) && field.source.ID != "" {
		if text, ok := textLines(field.source.ID); ok {
			snapshot = text
		}
	}
	m.updateEditor(snapshot, field, result)
}

func (m *mapper) updateTree(root *platform.AXNode, labelAsValue, applyAnnounce bool) treeUpdate {
	var result treeUpdate
	if m.byID == nil {
		m.byKey = make(map[nodeKey]*entry)
		m.byID = map[uint64]*entry{rootID: {node: node{id: rootID}}}
		m.ensureRelMaps()
		m.next = max(m.next, rootID)
		result.root = rootID
	}
	if root == nil {
		root = &emptyRoot
	}
	m.generation++
	var removed []uint64
	var rf relFrameState
	e := m.byID[rootID]
	m.visit(e, root, bounds(root.X, root.Y, root.W, root.H), collectionContext{}, tablePosition{}, labelAsValue, &result, &removed, &rf)
	for _, id := range removed {
		m.retire(id, &rf)
	}
	// Resolve LabelledBy/DescribedBy strictly AFTER all visit/visitEdges/retire
	// calls and BEFORE focus/ActiveDescendant post-resolution; both stages merge
	// into result.nodes via result.setMappedNode so every changed node appears once.
	m.resolveRelations(&rf, &result)
	result.focus = e.focus
	if result.focus == 0 {
		result.focus = rootID
	}
	field := m.byID[result.focus]
	// The field and its popup live in separate subtrees. Resolve the
	// relation after visiting both and retiring any obsolete targets.
	if id := field.source.ActiveDescendantID; id != "" {
		var active uint64
		if target := m.byKey[nodeKey{id: id}]; target != nil {
			active = target.node.id
		}
		if field.node.activeDescendant != active {
			field.node.activeDescendant = active
			result.setMappedNode(field.node, len(result.nodes), true)
		}
	}
	m.lastFocus = result.focus
	// Hold queued announcements across the initial tree update (result.root != 0)
	// so AccessKit sees an incremental update afterwards to fire live events.
	if applyAnnounce && result.root == 0 {
		m.applyAnnounceSlot(&result)
	}
	return result
}

func (m *mapper) child(parent uint64, index int, source *platform.AXNode) *entry {
	key := nodeKey{id: source.ID}
	if key.id == "" {
		key.parent, key.index = parent, index
	}
	e := m.byKey[key]
	if e == nil {
		e = &entry{key: key, node: node{id: m.allocate()}}
		m.byKey[key], m.byID[e.node.id] = e, e
	}
	return e
}

func (m *mapper) allocate() uint64 {
	m.next++
	return m.next
}

func explicitCoordinate(coordinate *int) *int {
	if coordinate != nil && *coordinate >= 0 {
		return coordinate
	}
	return nil
}

func (m *mapper) visit(e *entry, source *platform.AXNode, clip rect, collection collectionContext, position tablePosition, labelAsValue bool, result *treeUpdate, removed *[]uint64, rf *relFrameState) {
	e.generation = m.generation
	b := bounds(source.X, source.Y, source.W, source.H)
	if m.content > 0 && !b.overlaps(clip) {
		// A clip in a content space moves with the scroll offset. A hidden
		// node gets an empty rectangle, which does not, rather than one on
		// the clip's edge (ADR-096).
		b = rect{}
	} else {
		b = b.clipped(clip)
	}
	var shift [2]float64
	if source.Scroller {
		// The transform applies to the container's own bounds too. The
		// children's clip is then in their content space.
		shift = [2]float64{float64(source.ShiftX), float64(source.ShiftY)}
		b = b.translated(-shift[0], -shift[1])
	}
	if index := explicitCoordinate(source.RowIndex); index != nil {
		position.row = index
	}
	if index := explicitCoordinate(source.ColumnIndex); index != nil {
		position.column = index
	}
	if isTableCollectionRole(e.node.role) && e.node.role == roles[source.Role] {
		// A nested table has its own headers. Reuse the previous ones so
		// pointer equality can keep unchanged parts of its tree.
		collection.headers = e.collection.headers
	}
	if e.source == source && e.node.bounds == b && e.collection == collection &&
		e.node.table.samePosition(position) {
		return
	}
	n := describe(e.node.id, source, b, collection)
	n.shift, n.scroller = shift, source.Scroller
	if labelAsValue && n.role == roleLabel {
		// AT-SPI and Windows UIA derive the accessible name of a Label from Value (D1653, D2201).
		n.value = n.label
	}
	if m.textFields != nil && n.role == roleEditableComboBox {
		n.readOnly = source.ReadOnly || !hasAction(source, "set_value")
		// Install text editing actions with the focused snapshot.
		n.actions = slices.DeleteFunc(n.actions, func(a action) bool { return a == actionSetValue })
	}
	if source.Focused && source.ActiveDescendantID != "" {
		// Keep the old relation until update resolves the new target.
		n.activeDescendant = e.node.activeDescendant
	}
	if wantsNativeLabelledBy(source, n.role) && len(e.node.labelledBy) > 0 {
		n.labelledBy = e.node.labelledBy
		n.label = e.node.label
	}
	if wantsNativeDescribedBy(source) && len(e.node.describedBy) > 0 {
		n.describedBy = e.node.describedBy
	}
	tableRow := n.role == roleRow && isTableCollectionRole(collection.role)
	n.gridView = source.GridView || n.role == roleRow && collection.gridView
	rowCount, columnCount := explicitCoordinate(source.RowCount), explicitCoordinate(source.ColumnCount)
	switch {
	case isTableCollectionRole(n.role):
		var layout tableLayout
		layout.scan(source.Children)
		collection.headers = layout.headers.reuse(collection.headers)
		rowCount, columnCount = layout.counts(rowCount, columnCount)
	case tableRow && position.row == nil:
		position.row = collection.headers.rowIndex(source)
	}
	if rowCount != nil || columnCount != nil || position.row != nil || position.column != nil {
		n.table = &tableProperties{rowCount: rowCount, columnCount: columnCount, rowIndex: position.row, columnIndex: position.column}
	}
	sameContext := e.source != nil && e.collection == collection && e.node.role == n.role && e.node.gridView == n.gridView
	e.collection = collection
	switch n.role {
	case roleTable, roleTreeGrid:
		collection = collectionContext{role: n.role, headers: collection.headers}
	case roleGrid:
		collection = collectionContext{role: roleGrid, gridView: n.gridView}
	case roleList, roleListBox:
		collection = collectionContext{role: n.role}
	case roleRow:
		// Clear table/treegrid role and headers; keep roleGrid context for grid cells.
		if collection.role == roleGrid {
			collection = collectionContext{role: roleGrid, gridView: n.gridView}
		} else {
			collection = collectionContext{}
		}
	case roleCell, roleGridCell, roleColumnHeader, roleListItem, roleListBoxOption:
		// A collection inside a cell or item has its own semantics.
		collection = collectionContext{}
	}
	e.focus = 0
	if source.Focused {
		e.focus = n.id
	}
	trackSelection := source.Focused && source.ActiveDescendantID == "" && source.Role == "list" && isTableCollectionRole(e.collection.role) && !source.Multiselectable
	if source.Scroller {
		m.content++
		if axis, ok := m.edgeAxis(e, source, b, sameContext && !tableRow && !trackSelection && !isTableCollectionRole(n.role)); ok {
			m.visitEdges(e, source, b, axis, collection, labelAsValue, result, removed, rf)
			m.content--
			n.children = e.node.children
			if e.focus == 0 {
				e.focus = e.scroll.focus
			}
			m.commit(e, source, n, result, rf)
			return
		}
	}
	var selectedRows, column int
	var childFocus uint64
	for i, c := range source.Children {
		if c == nil || c.Role == "webview" {
			continue
		}
		child := m.child(n.id, i, c)
		var childPosition tablePosition
		if tableRow && isTableCellRole(c.Role) {
			childPosition = tablePosition{row: position.row, column: new(column)}
			column++
		}
		m.visit(child, c, b, collection, childPosition, labelAsValue, result, removed, rf)
		n.children = append(n.children, child.node.id)
		if trackSelection && c.Role == "row" && c.Selected {
			selectedRows++
			n.activeDescendant = child.node.id
		}
		if childFocus == 0 {
			childFocus = child.focus
		}
	}
	if e.focus == 0 {
		e.focus = childFocus
	}
	if selectedRows > 1 {
		n.activeDescendant = 0
	}
	for _, id := range e.node.children {
		if m.byID[id].generation != m.generation {
			*removed = append(*removed, id)
		}
	}
	e.scroll = nil
	if source.Scroller {
		m.content--
		e.scroll = &scrollEntry{clip: b, focus: childFocus, sorted: [2]bool{sortedChildren(source.Children, 0), sortedChildren(source.Children, 1)}}
	}
	m.commit(e, source, n, result, rf)
}

// commit publishes n when it changed and records the visit.
func (m *mapper) commit(e *entry, source *platform.AXNode, n node, result *treeUpdate, rf *relFrameState) {
	if e.source == nil || !sameNode(n, e.node) {
		result.nodes = append(result.nodes, n)
	}
	if m.textFields != nil {
		if source.ID != "" && hasFieldText(source) {
			if m.textFields[n.id] == nil {
				m.textFields[n.id] = &mappedEditor{}
			}
		} else if e.source != nil && hasFieldText(e.source) {
			delete(m.textFields, n.id)
		}
	}
	// Cache the incoming role. A shared row can move between collections
	// and need a different role even when its AXNode hasn't changed.
	if e.key.id != "" && len(m.rel.targetToHosts[e.key]) > 0 {
		if e.source == nil || accesskitDirectNameFrom(e.source, e.node) != accesskitDirectNameFrom(source, n) {
			rf.markDirtyTarget(e.key)
		}
	}
	e.source, e.node = source, n
	if hasDeclarableRelation(source, n.role) {
		m.syncRelationHostIndex(e, source, n.role)
		rf.visitedHosts = append(rf.visitedHosts, e.node.id)
	} else if m.rel.hosts[e.node.id] != nil {
		m.removeRelationHostIndex(e)
	}
}

// edgeAxis reports whether a scroll container's visit can skip the children
// that stay inside or outside its viewport, and the axis its content clip
// moved along: eligible is false where a child's mapping depends on more
// than its own subtree and the clip. The children must be the same, and
// their bounds sorted along that axis (ADR-096). An edge-only visit keeps
// the child list, so comparing either list rarely scans it.
func (m *mapper) edgeAxis(e *entry, source *platform.AXNode, clip rect, eligible bool) (int, bool) {
	s := e.scroll
	if !eligible || s == nil || !sameSlice(e.source.Children, source.Children) {
		return 0, false
	}
	axis := 1
	if s.clip.left != clip.left || s.clip.right != clip.right {
		if s.clip.top != clip.top || s.clip.bottom != clip.bottom {
			return 0, false
		}
		axis = 0
	}
	return axis, s.sorted[axis]
}

// visitEdges visits the children of a scroll container that can have
// entered or left its viewport: those meeting a band that an edge of its
// content clip moved across along axis. A child outside both bands is on
// the same side of each edge as before, so its clipped bounds, and with
// them its subtree's, are unchanged; its entry and the container's child
// list stay as they are.
func (m *mapper) visitEdges(e *entry, source *platform.AXNode, clip rect, axis int, collection collectionContext, labelAsValue bool, result *treeUpdate, removed *[]uint64, rf *relFrameState) {
	was0, was1 := e.scroll.clip.edges(axis)
	now0, now1 := clip.edges(axis)
	e.scroll.clip = clip
	bands := [][2]float64{{min(was0, now0), max(was0, now0)}, {min(was1, now1), max(was1, now1)}}
	if bands[1][0] < bands[0][0] {
		bands[0], bands[1] = bands[1], bands[0]
	}
	if bands[1][0] <= bands[0][1] {
		bands = [][2]float64{{bands[0][0], max(bands[0][1], bands[1][1])}}
	}
	children := source.Children
	for _, band := range bands {
		i := sort.Search(len(children), func(i int) bool {
			_, end := childBounds(children[i]).edges(axis)
			return end >= band[0]
		})
		for ; i < len(children); i++ {
			c := children[i]
			if start, _ := childBounds(c).edges(axis); start > band[1] {
				break
			}
			m.visit(m.child(e.node.id, i, c), c, clip, collection, tablePosition{}, labelAsValue, result, removed, rf)
		}
	}
}

func childBounds(c *platform.AXNode) rect { return bounds(c.X, c.Y, c.W, c.H) }

// sortedChildren reports whether the children's bounds start and end in
// order along axis, so that a binary search finds those meeting a band.
func sortedChildren(children []*platform.AXNode, axis int) bool {
	var start, end float64
	for i, c := range children {
		if c == nil || c.Role == "webview" {
			return false
		}
		s, e := childBounds(c).edges(axis)
		if i > 0 && (s < start || e < end) {
			return false
		}
		start, end = s, e
	}
	return true
}

// A table's logical size includes the leading header rows and the data list's
// model count. Scan past layout wrappers, stopping at each row or independent
// collection; cell descendants can contain their own unrelated tables.
type tableLayout struct {
	headers         tableHeaders
	dataList        *platform.AXNode
	headerColumns   int
	realizedColumns int
}

func (l *tableLayout) scan(children []*platform.AXNode) {
	for _, child := range children {
		if child == nil {
			continue
		}
		switch child.Role {
		case "list":
			if l.dataList == nil {
				l.dataList = child
				l.scan(child.Children)
			}
		case "group", "scrollarea":
			l.scan(child.Children)
		case "row":
			var headings, cells int
			for _, part := range child.Children {
				if part == nil {
					continue
				}
				switch part.Role {
				case "columnheader":
					headings++
				case "cell", "gridcell":
					cells++
				}
			}
			if l.dataList == nil && headings != 0 {
				if l.headers.indices == nil {
					l.headers.indices = make(map[*platform.AXNode]int)
				}
				l.headers.indices[child] = len(l.headers.indices)
				l.headerColumns = max(l.headerColumns, headings)
			}
			l.realizedColumns = max(l.realizedColumns, cells)
		}
	}
}

func (l *tableLayout) counts(rows, columns *int) (*int, *int) {
	if columns == nil {
		count := l.headerColumns
		if count == 0 {
			count = l.realizedColumns
		}
		columns = new(count)
	}
	if list := l.dataList; rows == nil && list != nil && list.Count != nil && *list.Count >= 0 {
		rows = new(len(l.headers.indices) + *list.Count)
	}
	return rows, columns
}

// Keep the inherited layout stable when the table changes without changing
// any header's position. This matters when scrolling reuses AXNode pointers.
func (h *tableHeaders) reuse(previous *tableHeaders) *tableHeaders {
	if len(h.indices) == 0 {
		return nil
	}
	if previous != nil && maps.Equal(h.indices, previous.indices) {
		return previous
	}
	return h
}

func (m *mapper) retire(id uint64, rf *relFrameState) {
	e := m.byID[id]
	if e == nil || e.generation == m.generation {
		return // a later visit found this node under another parent
	}
	for _, child := range e.node.children {
		m.retire(child, rf)
	}
	if m.rel.hosts[id] != nil {
		m.removeRelationHostIndex(e)
	}
	if e.key.id != "" && len(m.rel.targetToHosts[e.key]) > 0 {
		rf.markDirtyTarget(e.key)
	}
	delete(m.byID, id)
	delete(m.byKey, e.key)
	if m.textFields != nil && hasFieldText(e.source) {
		delete(m.textFields, id)
	}
}

func (m *mapper) ensureRelMaps() {
	if m.rel.hosts == nil {
		m.rel.hosts = make(map[uint64]*entry)
	}
	if m.rel.targetToHosts == nil {
		m.rel.targetToHosts = make(map[nodeKey]map[uint64]struct{})
	}
}

func wantsNativeLabelledBy(source *platform.AXNode, r role) bool {
	if source == nil {
		return false
	}
	if !source.LabelFromRelation {
		return false
	}
	if len(source.LabelledByIDs) == 0 {
		return false
	}
	if r == roleLabel {
		return false
	}
	return true
}

func wantsNativeDescribedBy(source *platform.AXNode) bool {
	if source == nil {
		return false
	}
	if !source.DescFromRelation {
		return false
	}
	return len(source.DescribedByIDs) > 0
}

func hasDeclarableRelation(source *platform.AXNode, r role) bool {
	if wantsNativeLabelledBy(source, r) {
		return true
	}
	return wantsNativeDescribedBy(source)
}

// collectDeclaredRelTargetKeys strictly respects wantsNativeLabelledBy and
// wantsNativeDescribedBy per field (closing Codex P1-2); keys are sorted only
// for targetToHosts reverse-index maintenance and NEVER for output order.
func collectDeclaredRelTargetKeys(source *platform.AXNode, r role) []nodeKey {
	var keys []nodeKey
	if wantsNativeLabelledBy(source, r) {
		for _, sid := range source.LabelledByIDs {
			if sid != "" {
				keys = append(keys, nodeKey{id: sid})
			}
		}
	}
	if wantsNativeDescribedBy(source) {
		for _, sid := range source.DescribedByIDs {
			if sid != "" {
				keys = append(keys, nodeKey{id: sid})
			}
		}
	}
	if len(keys) <= 1 {
		return keys
	}
	slices.SortFunc(keys, func(a, b nodeKey) int { return strings.Compare(a.id, b.id) })
	return slices.Compact(keys)
}

func (m *mapper) syncRelationHostIndex(e *entry, source *platform.AXNode, r role) {
	m.ensureRelMaps()
	nextKeys := collectDeclaredRelTargetKeys(source, r)
	if m.rel.hosts[e.node.id] == e && slices.Equal(e.relTargetKeys, nextKeys) {
		return
	}
	for _, oldKey := range e.relTargetKeys {
		if subs := m.rel.targetToHosts[oldKey]; subs != nil {
			delete(subs, e.node.id)
			if len(subs) == 0 {
				delete(m.rel.targetToHosts, oldKey)
			}
		}
	}
	for _, key := range nextKeys {
		subs := m.rel.targetToHosts[key]
		if subs == nil {
			subs = make(map[uint64]struct{})
			m.rel.targetToHosts[key] = subs
		}
		subs[e.node.id] = struct{}{}
	}
	e.relTargetKeys = nextKeys
	m.rel.hosts[e.node.id] = e
}

func (m *mapper) removeRelationHostIndex(e *entry) {
	for _, oldKey := range e.relTargetKeys {
		if subs := m.rel.targetToHosts[oldKey]; subs != nil {
			delete(subs, e.node.id)
			if len(subs) == 0 {
				delete(m.rel.targetToHosts, oldKey)
			}
		}
	}
	e.relTargetKeys = nil
	e.relLabelNames = nil
	delete(m.rel.hosts, e.node.id)
}

func accesskitDirectNameFrom(source *platform.AXNode, n node) string {
	if source == nil {
		return ""
	}
	if source.LabelFromRelation {
		return ""
	}
	if n.role == roleLabel {
		// Disassembly of accesskit_consumer 0.23.2 (0xff1c cmp w8, #0x3):
		// Role::Label reads Node::value() exclusively, never Node::label().
		if n.value == "" {
			return ""
		}
		if n.value != source.Label {
			return ""
		}
		return n.value
	}
	return n.label
}

func accesskitDirectName(target *entry) string {
	if target == nil {
		return ""
	}
	return accesskitDirectNameFrom(target.source, target.node)
}

// resolveAccessKitRelationList walks ids in declaration order and filters out
// empty, missing, self-referential, nameless, or duplicate targets item-by-item
// (aligning with ADR-104:234-238 and Core evalRefList; closing Codex P1-3).
// It falls back to scalar only when ZERO surviving valid targets remain.
func (m *mapper) resolveAccessKitRelationList(host *entry, ids []string) (outIDs []uint64, outNames []string, ok bool) {
	outIDs = make([]uint64, 0, len(ids))
	outNames = make([]string, 0, len(ids))
	for _, sid := range ids {
		if sid == "" {
			continue
		}
		target := m.byKey[nodeKey{id: sid}]
		if target == nil {
			continue
		}
		if target.node.id == host.node.id {
			continue
		}
		name := accesskitDirectName(target)
		if name == "" {
			continue
		}
		if slices.Contains(outIDs, target.node.id) {
			continue
		}
		outIDs = append(outIDs, target.node.id)
		outNames = append(outNames, name)
	}
	if len(outIDs) == 0 {
		return nil, nil, false
	}
	return outIDs, outNames, true
}

func (m *mapper) resolveRelations(rf *relFrameState, result *treeUpdate) {
	if len(rf.visitedHosts) == 0 && len(rf.dirtyTargets) == 0 {
		m.rel.lastResolved = 0
		return
	}
	candidates := make([]uint64, 0, len(rf.visitedHosts))
	candidates = append(candidates, rf.visitedHosts...)
	for key := range rf.dirtyTargets {
		for hostID := range m.rel.targetToHosts[key] {
			candidates = append(candidates, hostID)
		}
	}
	slices.Sort(candidates)
	candidates = slices.Compact(candidates)
	resolved := 0
	for _, hostID := range candidates {
		e := m.rel.hosts[hostID]
		if e == nil || e.source == nil {
			continue
		}
		resolved++
		var wantLabelledBy []uint64
		var wantLabelNames []string
		wantLabel := e.source.Label
		if wantsNativeLabelledBy(e.source, e.node.role) {
			if ids, names, ok := m.resolveAccessKitRelationList(e, e.source.LabelledByIDs); ok && joinedNamesEqual(names, e.source.Label) {
				wantLabelledBy = ids
				wantLabelNames = names
				wantLabel = ""
			}
		}
		var wantDescribedBy []uint64
		if wantsNativeDescribedBy(e.source) {
			if ids, _, ok := m.resolveAccessKitRelationList(e, e.source.DescribedByIDs); ok {
				wantDescribedBy = ids
			}
		}
		changed := !slices.Equal(e.node.labelledBy, wantLabelledBy) ||
			!slices.Equal(e.relLabelNames, wantLabelNames) ||
			e.node.label != wantLabel ||
			!slices.Equal(e.node.describedBy, wantDescribedBy)
		if changed {
			e.node.labelledBy = wantLabelledBy
			e.relLabelNames = wantLabelNames
			e.node.label = wantLabel
			e.node.describedBy = wantDescribedBy
			result.setMappedNode(e.node, len(result.nodes), true)
		}
	}
	m.rel.lastResolved = resolved
}

func joinedNamesEqual(names []string, want string) bool {
	if len(names) == 1 {
		return names[0] == want
	}
	return strings.Join(names, " ") == want
}
