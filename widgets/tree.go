package widgets

import (
	"maps"
	"math"
	"slices"

	"github.com/linuxsong/ambi/core"
)

const (
	defaultTreeIndent    float32 = 16
	inlineAncestorCap            = 32
	maxTreeDepth                 = 256
	inlineExpandBatchCap         = 16
	treeFNVOffset64      uint64  = 14695981039346656037
	treeFNVPrime64       uint64  = 1099511628211
)

var (
	treeDisclosureStyle            = core.NewStyle().Width(16).Height(16).Shrink(0).MarginEnd(4).JustifyContent(core.Center).AlignItems(core.Center).Build()
	treeDisclosureInteractiveStyle = core.NewStyle().Width(16).Height(16).Shrink(0).MarginEnd(4).JustifyContent(core.Center).AlignItems(core.Center).Cursor(core.CursorPointer).Build()
	treeLeafSpacerStyle            = core.NewStyle().Width(16).Height(16).Shrink(0).MarginEnd(4).Build()
	treeContentStyle               = core.NewStyle().Grow(1).Shrink(1).MinWidth(0).Build()
	treeChevronDownStyle           = core.NewStyle().Width(6).Height(6).Shrink(0).MarginBottom(2).BorderRightWidth(1.5).BorderBottomWidth(1.5).BorderColor(core.ColorText).RotationEffect(math.Pi / 4).Build()
	treeChevronRightStyle          = core.NewStyle().Width(6).Height(6).Shrink(0).MarginEnd(2).BorderRightWidth(1.5).BorderBottomWidth(1.5).BorderColor(core.ColorText).RotationEffect(-math.Pi / 4).Build()
	treeChevronLeftStyle           = core.NewStyle().Width(6).Height(6).Shrink(0).MarginEnd(2).BorderRightWidth(1.5).BorderBottomWidth(1.5).BorderColor(core.ColorText).RotationEffect(3 * math.Pi / 4).Build()
)

// TreeModel provides hierarchical items for Tree and future multi-column trees.
// Key must return a stable, unique business key across reachable items; it is
// used directly (without manual pre-escaping) for VirtualScroll ItemKey,
// Selection membership, and derived row IDs (<treeID>-row-<rawKey>).
// Children is invoked only for expanded branch items; HasChildren allows
// rendering disclosure chevrons lazily before children are loaded.
type TreeModel[T any] interface {
	Roots() []T
	Children(item T) []T
	HasChildren(item T) bool
	Key(item T) string
}

type sliceTreeModel[T any] struct {
	roots    []T
	key      func(T) string
	children func(T) []T
}

// TreeOf adapts an in-memory hierarchy to TreeModel. roots is shallow-copied.
// Because HasChildren checks len(children(item)) > 0, TreeOf is an eager
// in-memory convenience adapter; true lazy child loading is provided by
// implementing TreeModel directly. Nil key or children functions degrade safely
// without panicking.
func TreeOf[T any](roots []T, key func(T) string, children func(T) []T) TreeModel[T] {
	return &sliceTreeModel[T]{
		roots:    slices.Clone(roots),
		key:      key,
		children: children,
	}
}

func (m *sliceTreeModel[T]) Roots() []T {
	return m.roots
}

func (m *sliceTreeModel[T]) Children(item T) []T {
	if m.children == nil {
		return nil
	}
	return m.children(item)
}

func (m *sliceTreeModel[T]) HasChildren(item T) bool {
	if m.children == nil {
		return false
	}
	return len(m.children(item)) > 0
}

func (m *sliceTreeModel[T]) Key(item T) string {
	if m.key == nil {
		return ""
	}
	return m.key(item)
}

// TreeElement configures a virtualized hierarchical tree. The container fills
// its parent by default; Style can override either dimension.
type TreeElement[T any] struct {
	common              commonConfig
	model               TreeModel[T]
	row                 func(cx *core.Cx, item T) core.Element
	rowHeight           float32
	rowHeightAt         func(item T) float32
	version             uint64
	overscan            int
	indent              float32
	controller          *core.ScrollController
	visibility          core.ScrollbarVisibility
	chain               core.ScrollChainBehavior
	onScroll            func(cx *core.Cx, info core.ScrollInfo)
	expanded            func(key string) bool
	hasExpanded         bool
	defaultExpanded     []string
	onExpand            func(cx *core.Cx, key string, expanded bool)
	expandOnDoubleClick bool
	mode                SelectionMode
	selection           Selection
	hasSelection        bool
	initial             Selection
	onChange            func(cx *core.Cx, sel Selection)
	itemDisabled        func(item T) bool
	dividers            bool
	gap                 float32
	empty               core.Element
	rowStyle            core.PartStyle
	focusable           bool
	hasFocusable        bool
	typeahead           func(item T) string
	activate            func(cx *core.Cx, key string, item T)
	onKey               core.KeyHandler
	onMenu              core.ContextMenuHandler
	itemMenu            func(cx *core.Cx, key string, item T, ev core.ContextMenuEvent) bool
	role                core.SemanticRole
	label               string
	hasLabel            bool
	disabled            bool
}

// Tree builds visible rows from model using lazy pre-order flattening.
// Nil model renders an empty tree; nil row degrades to an empty Div per row.
func Tree[T any](model TreeModel[T], row func(cx *core.Cx, item T) core.Element) *TreeElement[T] {
	return &TreeElement[T]{
		model:  model,
		row:    row,
		indent: defaultTreeIndent,
		role:   core.RoleTree,
	}
}

// RowHeight sets a uniform row height in logical pixels. Nonpositive or
// non-finite values fall back to the current control metrics.
func (e *TreeElement[T]) RowHeight(height float32) *TreeElement[T] {
	if e != nil {
		e.rowHeight = max(0, sanitizeFinite(height))
	}
	return e
}

// RowHeightAt sets per-row heights, overriding RowHeight while fn is non-nil.
// Nonpositive or non-finite heights returned for a row fall back to the default row height.
func (e *TreeElement[T]) RowHeightAt(fn func(item T) float32) *TreeElement[T] {
	if e != nil {
		e.rowHeightAt = fn
	}
	return e
}

// DataVersion controls variable-height cache invalidation. Zero rescans on
// parent reconciliation; nonzero values are mixed with the visible projection
// geometry hash, resolved row height, and gap.
func (e *TreeElement[T]) DataVersion(version uint64) *TreeElement[T] {
	if e != nil {
		e.version = version
	}
	return e
}

// Overscan sets the number of extra rows rendered on each side of the viewport.
func (e *TreeElement[T]) Overscan(count int) *TreeElement[T] {
	if e != nil {
		e.overscan = count
	}
	return e
}

// Indent sets the logical per-level indentation in pixels (default 16px).
// Explicit zero is valid; negative or non-finite values clamp to zero.
func (e *TreeElement[T]) Indent(pixels float32) *TreeElement[T] {
	if e != nil {
		e.indent = max(0, sanitizeFinite(pixels))
	}
	return e
}

// Controller attaches a scroll controller. Nil restores the internal controller.
func (e *TreeElement[T]) Controller(ctrl *core.ScrollController) *TreeElement[T] {
	if e != nil {
		e.controller = ctrl
	}
	return e
}

// ScrollbarVisibility sets vertical scrollbar visibility.
func (e *TreeElement[T]) ScrollbarVisibility(vis core.ScrollbarVisibility) *TreeElement[T] {
	if e != nil {
		e.visibility = vis
	}
	return e
}

// ScrollChain sets scroll propagation at the tree boundaries.
func (e *TreeElement[T]) ScrollChain(chain core.ScrollChainBehavior) *TreeElement[T] {
	if e != nil {
		e.chain = chain
	}
	return e
}

// OnScroll handles scroll updates.
func (e *TreeElement[T]) OnScroll(fn func(cx *core.Cx, info core.ScrollInfo)) *TreeElement[T] {
	if e != nil {
		e.onScroll = fn
	}
	return e
}

// Expanded controls branch expansion state when fn is non-nil; passing nil
// restores uncontrolled expansion state.
func (e *TreeElement[T]) Expanded(fn func(key string) bool) *TreeElement[T] {
	if e != nil {
		e.expanded = fn
		e.hasExpanded = fn != nil
	}
	return e
}

// DefaultExpanded sets the initial uncontrolled expanded keys on first mount.
func (e *TreeElement[T]) DefaultExpanded(keys ...string) *TreeElement[T] {
	if e != nil {
		e.defaultExpanded = slices.Clone(keys)
	}
	return e
}

// OnExpand receives expansion proposals in controlled mode or change
// notifications in uncontrolled mode.
func (e *TreeElement[T]) OnExpand(fn func(cx *core.Cx, key string, expanded bool)) *TreeElement[T] {
	if e != nil {
		e.onExpand = fn
	}
	return e
}

// ExpandOnDoubleClick toggles branch expansion on double click when enabled.
// Leaf rows still invoke OnActivate.
func (e *TreeElement[T]) ExpandOnDoubleClick(enabled bool) *TreeElement[T] {
	if e != nil {
		e.expandOnDoubleClick = enabled
	}
	return e
}

// SelectionMode enables single or multiple selection. Unknown modes disable
// selection. In multiple mode, Mod+A selects only selectable visible rows in
// the current expanded projection.
func (e *TreeElement[T]) SelectionMode(mode SelectionMode) *TreeElement[T] {
	if e != nil {
		e.mode = mode
	}
	return e
}

// Selection controls the selected keys. Edits are proposed through OnSelectionChange.
func (e *TreeElement[T]) Selection(sel Selection) *TreeElement[T] {
	if e != nil {
		e.selection = sel
		e.hasSelection = true
	}
	return e
}

// DefaultSelection sets the initial uncontrolled selection. Single mode keeps
// at most one key in visible tree order.
func (e *TreeElement[T]) DefaultSelection(sel Selection) *TreeElement[T] {
	if e != nil {
		e.initial = sel
	}
	return e
}

// OnSelectionChange receives selection changes from user interaction.
func (e *TreeElement[T]) OnSelectionChange(fn func(cx *core.Cx, sel Selection)) *TreeElement[T] {
	if e != nil {
		e.onChange = fn
	}
	return e
}

// ItemDisabled marks items unavailable for navigation, selection, activation,
// and expansion.
func (e *TreeElement[T]) ItemDisabled(isDisabled func(item T) bool) *TreeElement[T] {
	if e != nil {
		e.itemDisabled = isDisabled
	}
	return e
}

// Dividers draws a 1px separator between adjacent visible rows.
func (e *TreeElement[T]) Dividers(show bool) *TreeElement[T] {
	if e != nil {
		e.dividers = show
	}
	return e
}

// Gap reserves extra space after each visible row.
func (e *TreeElement[T]) Gap(pixels float32) *TreeElement[T] {
	if e != nil {
		e.gap = max(0, sanitizeFinite(pixels))
	}
	return e
}

// Empty sets a single replacement element rendered when the tree has no roots.
func (e *TreeElement[T]) Empty(el core.Element) *TreeElement[T] {
	if e != nil {
		e.empty = el
	}
	return e
}

// RowStyle customizes instance-level Base, Selected, and Highlighted row styles.
func (e *TreeElement[T]) RowStyle(style core.PartStyle) *TreeElement[T] {
	if e != nil {
		e.rowStyle = style
	}
	return e
}

// Focusable overrides the default container focusability (which defaults to
// whether the tree supports keyboard navigation or expansion).
func (e *TreeElement[T]) Focusable(focusable bool) *TreeElement[T] {
	if e != nil {
		e.focusable = focusable
		e.hasFocusable = true
	}
	return e
}

// Typeahead enables case-insensitive prefix navigation across visible enabled
// rows with a one-second reset timeout.
func (e *TreeElement[T]) Typeahead(fn func(item T) string) *TreeElement[T] {
	if e != nil {
		e.typeahead = fn
	}
	return e
}

// OnActivate handles Enter, non-expanding double clicks, and semantic activate.
func (e *TreeElement[T]) OnActivate(fn func(cx *core.Cx, key string, item T)) *TreeElement[T] {
	if e != nil {
		e.activate = fn
	}
	return e
}

// OnKeyDown runs before built-in tree keyboard handling. Returning true consumes
// the key event.
func (e *TreeElement[T]) OnKeyDown(fn core.KeyHandler) *TreeElement[T] {
	if e != nil {
		e.onKey = fn
	}
	return e
}

// OnContextMenu handles context menu requests not consumed by a row.
func (e *TreeElement[T]) OnContextMenu(fn core.ContextMenuHandler) *TreeElement[T] {
	if e != nil {
		e.onMenu = fn
	}
	return e
}

// OnItemContextMenu handles pointer context requests on a row and keyboard
// context requests on the active row without changing selection.
func (e *TreeElement[T]) OnItemContextMenu(fn func(cx *core.Cx, key string, item T, ev core.ContextMenuEvent) bool) *TreeElement[T] {
	if e != nil {
		e.itemMenu = fn
	}
	return e
}

// Role sets the container's accessibility role, defaulting to core.RoleTree.
func (e *TreeElement[T]) Role(role core.SemanticRole) *TreeElement[T] {
	if e != nil {
		e.role = role
	}
	return e
}

// Label sets the accessible label on the tree root.
func (e *TreeElement[T]) Label(label string) *TreeElement[T] {
	if e != nil {
		e.label = label
		e.hasLabel = true
	}
	return e
}

// Disabled disables the tree container and its descendants.
func (e *TreeElement[T]) Disabled(disabled bool) *TreeElement[T] {
	if e != nil {
		e.disabled = disabled
	}
	return e
}

// Style appends custom styles onto the tree root.
func (e *TreeElement[T]) Style(styles ...core.Style) *TreeElement[T] {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the tree root.
func (e *TreeElement[T]) Paint(b core.PaintBindings) *TreeElement[T] {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the tree root node.
func (e *TreeElement[T]) Ref(r *core.Ref) *TreeElement[T] {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the tree root as privacy-sensitive.
func (e *TreeElement[T]) Private() *TreeElement[T] {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the tree root. Visible rows derive
// id + "-row-" + rawKey and branch chevrons derive id + "-disclosure-" + rawKey.
func (e *TreeElement[T]) ID(id string) *TreeElement[T] {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the tree shell.
func (e *TreeElement[T]) ScopeID(scope string) *TreeElement[T] {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the tree shell.
func (e *TreeElement[T]) Key(key string) *TreeElement[T] {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the tree shell.
func (e *TreeElement[T]) GlobalKey(key core.GlobalKey) *TreeElement[T] {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

// Element freezes the configuration and mounts the tree component.
func (e *TreeElement[T]) Element() core.Element {
	if e == nil {
		return nil
	}
	p := *e
	p.defaultExpanded = slices.Clone(e.defaultExpanded)
	p.common = e.common.freeze()
	if empty, ok := core.SingleSlot(e.empty); ok {
		p.empty = empty
	} else {
		p.empty = nil
	}
	if p.mode > SelectionModeMultiple {
		p.mode = SelectionModeNone
	}
	if !p.hasFocusable {
		p.focusable = p.navigable()
	}
	return applyMountedIdentity(core.MountWith(&p, newTreeComponent[T]), p.common.ident)
}

func (e *TreeElement[T]) canExpand() bool {
	return !e.hasExpanded || e.onExpand != nil
}

func (e *TreeElement[T]) navigable() bool {
	return e.mode != SelectionModeNone || e.activate != nil || e.typeahead != nil || e.canExpand()
}

func (e *TreeElement[T]) tracksActive() bool {
	return !e.disabled && (e.navigable() || e.itemMenu != nil)
}

func (e *TreeElement[T]) effectiveSelection(v collectionView, local Selection) Selection {
	if e.mode == SelectionModeNone {
		return SelectionNone()
	}
	if e.hasSelection {
		local = e.selection
	}
	if e.mode != SelectionModeSingle || local.IsEmpty() {
		return local
	}
	if _, ok := local.Single(); ok {
		return local
	}
	for i := range v.count {
		if v.selectable(i) && local.Contains(v.keyAt(i)) {
			return SelectionOf(v.keyAt(i))
		}
	}
	return SelectionNone()
}

// treeExpandedSet is an immutable key set for uncontrolled branch expansion.
type treeExpandedSet struct {
	keys map[string]struct{}
}

func newTreeExpandedSet(keys []string) *treeExpandedSet {
	if len(keys) == 0 {
		return nil
	}
	m := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		m[k] = struct{}{}
	}
	return &treeExpandedSet{keys: m}
}

func (s *treeExpandedSet) contains(key string) bool {
	if s == nil {
		return false
	}
	_, ok := s.keys[key]
	return ok
}

func (s *treeExpandedSet) withSet(key string, open bool) (*treeExpandedSet, bool) {
	if s.contains(key) == open {
		return s, false
	}
	var m map[string]struct{}
	if s != nil {
		m = maps.Clone(s.keys)
	} else {
		m = make(map[string]struct{}, 1)
	}
	if open {
		m[key] = struct{}{}
	} else {
		delete(m, key)
	}
	if len(m) == 0 {
		return nil, true
	}
	return &treeExpandedSet{keys: m}, true
}

func (s *treeExpandedSet) withAdded(keys []string) (*treeExpandedSet, bool) {
	need := 0
	for _, k := range keys {
		if !s.contains(k) {
			need++
		}
	}
	if need == 0 {
		return s, false
	}
	var m map[string]struct{}
	if s != nil {
		m = make(map[string]struct{}, len(s.keys)+need)
		maps.Copy(m, s.keys)
	} else {
		m = make(map[string]struct{}, need)
	}
	for _, k := range keys {
		m[k] = struct{}{}
	}
	return &treeExpandedSet{keys: m}, true
}

type treeExpandState struct {
	expanded *treeExpandedSet
}

// treeKeyPath stores immutable last-observed ancestor business keys from
// nearest parent upward to the root: [parent, grandparent, ..., root].
// Nil for root rows.
type treeKeyPath struct {
	keys []string
}

func treeKeyPathEqual(a, b *treeKeyPath) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return slices.Equal(a.keys, b.keys)
}

type treeSelectState struct {
	selectionEngine
	activeAncestors *treeKeyPath
	selection       Selection
}

func (s treeSelectState) hasActiveCursor() bool {
	return s.activeKey != "" || s.activeHint >= 0 || s.activeAncestors != nil
}

type treeRow[T any] struct {
	key  string
	item T
}

type treeRowMeta struct {
	parent   int32  // -1 for root rows
	level    uint16 // 1-based depth (root = 1)
	setIndex uint32 // 0-based contiguous sibling index under parent
	setCount uint32 // contiguous valid sibling count under parent
	branch   bool
	open     bool
	disabled bool
}

type treeProjection[T any] struct {
	rows          []treeRow[T]
	meta          []treeRowMeta
	hasDisabled   bool
	structureHash uint64
}

func (p *treeProjection[T]) view() collectionView {
	return collectionView{
		count: len(p.rows),
		keyAt: func(i int) string { return p.rows[i].key },
		selectable: func(i int) bool {
			return !p.meta[i].disabled
		},
		hasUnselectable: p.hasDisabled,
	}
}

func (p *treeProjection[T]) ancestorPath(index int) *treeKeyPath {
	if index < 0 || index >= len(p.meta) {
		return nil
	}
	parent := p.meta[index].parent
	if parent < 0 {
		return nil
	}
	keys := make([]string, 0, int(p.meta[index].level)-1)
	for cur := parent; cur >= 0; cur = p.meta[cur].parent {
		keys = append(keys, p.rows[cur].key)
	}
	return &treeKeyPath{keys: keys}
}

type treeAncestorTracker struct {
	inline [inlineAncestorCap]string
	count  int
	spill  map[string]struct{}
}

func (t *treeAncestorTracker) contains(key string) bool {
	if key == "" {
		return false
	}
	if t.spill != nil {
		_, ok := t.spill[key]
		return ok
	}
	for i := range t.count {
		if t.inline[i] == key {
			return true
		}
	}
	return false
}

func (t *treeAncestorTracker) push(key string) bool {
	if key == "" {
		return false
	}
	if t.spill != nil {
		t.spill[key] = struct{}{}
		t.count++
		return true
	}
	if t.count < inlineAncestorCap {
		t.inline[t.count] = key
		t.count++
		return true
	}
	t.spill = make(map[string]struct{}, inlineAncestorCap*2)
	for i := range t.count {
		t.spill[t.inline[i]] = struct{}{}
	}
	t.spill[key] = struct{}{}
	t.count++
	return true
}

func (t *treeAncestorTracker) pop(key string) {
	t.count--
	if t.spill != nil {
		delete(t.spill, key)
		return
	}
	t.inline[t.count] = ""
}

type treeFlattener[T any] struct {
	model        TreeModel[T]
	expanded     func(string) bool
	hasExpanded  bool
	local        *treeExpandedSet
	itemDisabled func(T) bool
	ancestors    treeAncestorTracker
	proj         *treeProjection[T]
	hash         uint64
}

func (f *treeFlattener[T]) isExpanded(key string) bool {
	if f.hasExpanded {
		return f.expanded(key)
	}
	return f.local.contains(key)
}

func fnvMixUint64(h, x uint64) uint64 {
	for range 8 {
		h ^= x & 0xff
		h *= treeFNVPrime64
		x >>= 8
	}
	return h
}

func fnvMixRow(h uint64, key string, level uint16) uint64 {
	h = fnvMixUint64(h, uint64(len(key)))
	for i := range len(key) {
		h ^= uint64(key[i])
		h *= treeFNVPrime64
	}
	h = fnvMixUint64(h, uint64(level))
	return h
}

func flattenTree[T any](
	model TreeModel[T],
	expanded func(string) bool,
	hasExpanded bool,
	local *treeExpandedSet,
	itemDisabled func(T) bool,
) *treeProjection[T] {
	proj := &treeProjection[T]{structureHash: treeFNVOffset64}
	if model == nil {
		return proj
	}
	roots := model.Roots()
	if len(roots) == 0 {
		return proj
	}
	proj.rows = make([]treeRow[T], 0, len(roots))
	proj.meta = make([]treeRowMeta, 0, len(roots))
	fl := treeFlattener[T]{
		model:        model,
		expanded:     expanded,
		hasExpanded:  hasExpanded,
		local:        local,
		itemDisabled: itemDisabled,
		proj:         proj,
		hash:         treeFNVOffset64,
	}
	fl.walk(roots, -1, 1)
	proj.structureHash = fl.hash
	return proj
}

func (f *treeFlattener[T]) walk(items []T, parentIdx int32, depth int) {
	startRow := len(f.proj.meta)
	validPos := 0
	for _, item := range items {
		key := f.model.Key(item)
		if f.ancestors.contains(key) {
			continue
		}
		branch := f.model.HasChildren(item)
		open := branch && f.isExpanded(key)
		disabled := f.itemDisabled != nil && f.itemDisabled(item)
		if disabled {
			f.proj.hasDisabled = true
		}
		rowIdx := int32(len(f.proj.rows))
		f.proj.rows = append(f.proj.rows, treeRow[T]{key: key, item: item})
		f.proj.meta = append(f.proj.meta, treeRowMeta{
			parent:   parentIdx,
			level:    uint16(depth),
			setIndex: uint32(validPos),
			setCount: uint32(len(items)),
			branch:   branch,
			open:     open,
			disabled: disabled,
		})
		f.hash = fnvMixRow(f.hash, key, uint16(depth))
		validPos++
		if !open {
			continue
		}
		if depth >= maxTreeDepth {
			continue
		}
		children := f.model.Children(item)
		if len(children) == 0 {
			continue
		}
		pushed := f.ancestors.push(key)
		f.walk(children, rowIdx, depth+1)
		if pushed {
			f.ancestors.pop(key)
		}
	}
	if validPos != len(items) {
		count := uint32(validPos)
		for k := startRow; k < len(f.proj.meta); k++ {
			if f.proj.meta[k].parent == parentIdx {
				f.proj.meta[k].setCount = count
			}
		}
	}
}

func mixTreeVersion(version, structureHash uint64, rowHeight, gap float32) uint64 {
	h := version ^ 0x9e3779b97f4a7c15
	h ^= structureHash + 0x9e3779b97f4a7c15 + (h << 6) + (h >> 2)
	geom := (uint64(math.Float32bits(rowHeight)) << 32) | uint64(math.Float32bits(gap))
	h ^= geom + 0x9e3779b97f4a7c15 + (h << 6) + (h >> 2)
	h ^= h >> 30
	h *= 0xbf58476d1ce4e5b9
	h ^= h >> 27
	h *= 0x94d049bb133111eb
	h ^= h >> 31
	return h | 1
}

// resolveTreeActiveIndex is the sole pure active-row resolver shared by Build,
// event interaction, and reconcileActiveCursor.
func resolveTreeActiveIndex[T any](proj *treeProjection[T], st treeSelectState, sel Selection) (int, bool) {
	v := proj.view()
	if idx := v.resolveKeyIndex(st.activeKey, st.activeHint); idx >= 0 {
		return idx, true
	}
	if st.activeAncestors != nil {
		for _, ancKey := range st.activeAncestors.keys {
			if ancIdx := v.resolveKeyIndex(ancKey, 0); ancIdx >= 0 {
				return ancIdx, false
			}
		}
	}
	return st.resolveActiveIndex(v, sel), false
}

func reconcileActiveCursor[T any](
	proj *treeProjection[T],
	st treeSelectState,
	sel Selection,
	trackActive bool,
) (next treeSelectState, scrollIdx int, changed bool) {
	next = st
	scrollIdx = -1
	if !trackActive {
		if st.hasActiveCursor() {
			next.activeKey = ""
			next.activeHint = -1
			next.activeAncestors = nil
			return next, -1, true
		}
		return st, -1, false
	}
	resolved, exact := resolveTreeActiveIndex(proj, st, sel)
	if resolved < 0 {
		if st.hasActiveCursor() {
			next.activeKey = ""
			next.activeHint = -1
			next.activeAncestors = nil
			return next, -1, true
		}
		return st, -1, false
	}
	wantPath := proj.ancestorPath(resolved)
	if exact {
		if !treeKeyPathEqual(st.activeAncestors, wantPath) {
			next.activeHint = resolved
			next.activeAncestors = wantPath
			return next, -1, true
		}
		return st, -1, false
	}
	next.activeKey = proj.rows[resolved].key
	next.activeHint = resolved
	next.activeAncestors = wantPath
	if st.activeHint >= 0 {
		scrollIdx = resolved
	}
	return next, scrollIdx, true
}

type treeComponent[T any] struct {
	props           core.ReadSource[*TreeElement[T]]
	expandState     *core.State[treeExpandState]
	selectState     *core.State[treeSelectState]
	projection      *core.Computed[*treeProjection[T]]
	activeRef       *core.Ref
	fallback        *core.ScrollController
	search          typeaheadState
	lastPointerMods core.Modifiers
}

func newTreeComponent[T any](ic *core.InitContext, props core.ReadSource[*TreeElement[T]]) *treeComponent[T] {
	p := props.Peek()
	c := &treeComponent[T]{
		props:       props,
		expandState: core.NewState(treeExpandState{expanded: newTreeExpandedSet(p.defaultExpanded)}),
		activeRef:   core.NewRef(),
		fallback:    core.NewScrollController(),
	}
	c.projection = core.NewComputed(func(rc core.ReadContext) *treeProjection[T] {
		cur := c.props.Get(rc)
		var local *treeExpandedSet
		if !cur.hasExpanded {
			local = c.expandState.Get(rc).expanded
		}
		return flattenTree(cur.model, cur.expanded, cur.hasExpanded, local, cur.itemDisabled)
	})
	var initSel treeSelectState
	initSel.activeHint, initSel.anchorHint = -1, -1
	if !p.hasSelection {
		initSel.selection = p.initial
	}
	if p.tracksActive() {
		proj := c.projection.Peek()
		sel := p.effectiveSelection(proj.view(), initSel.selection)
		initSel, _, _ = reconcileActiveCursor(proj, initSel, sel, true)
	}
	c.selectState = core.NewState(initSel)
	core.Effect(ic, func(cx *core.Cx) func() {
		cur := c.props.Get(cx)
		proj := c.projection.Get(cx)
		st := c.selectState.Peek()
		sel := cur.effectiveSelection(proj.view(), st.selection)
		next, scrollIdx, changed := reconcileActiveCursor(proj, st, sel, cur.tracksActive())
		if !changed {
			return nil
		}
		c.selectState.Set(next)
		if scrollIdx >= 0 {
			c.controllerFor(cur).ScrollToIndex(cx, scrollIdx, core.ScrollOptions{})
		}
		return nil
	})
	return c
}

func (c *treeComponent[T]) controllerFor(p *TreeElement[T]) *core.ScrollController {
	if p.controller != nil {
		return p.controller
	}
	return c.fallback
}

func (c *treeComponent[T]) OnUnmount() {
	c.search.stop()
}

// treeFrame holds immutable derived values for one Build pass.
type treeFrame[T any] struct {
	*TreeElement[T]
	component *treeComponent[T]
	proj      *treeProjection[T]
	active    int
	selected  Selection
	dir       core.LayoutDirection
}

func (c *treeComponent[T]) Build(cx *core.Cx) core.Element {
	p := *c.props.Get(cx)
	proj := c.projection.Get(cx)
	state := c.selectState.Get(cx)
	if p.rowHeight <= 0 {
		p.rowHeight = resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale()).minHeight
	}
	p.controller = c.controllerFor(&p)
	f := &treeFrame[T]{
		TreeElement: &p,
		component:   c,
		proj:        proj,
		active:      -1,
		dir:         cx.LayoutDirection(),
	}
	v := proj.view()
	f.selected = p.effectiveSelection(v, state.selection)
	if p.tracksActive() {
		f.active, _ = resolveTreeActiveIndex(proj, state, f.selected)
	}
	sem := core.NewSemantics().Role(p.role).Count(len(proj.rows))
	if p.hasLabel {
		sem.Label(p.label)
	}
	if p.mode == SelectionModeMultiple {
		sem.Multiselectable(true)
	}
	if f.active >= 0 {
		sem.ActiveDescendant(c.activeRef)
	}
	root := f.root(v.keyAt)
	if p.itemMenu != nil || p.onMenu != nil {
		root = core.OnContextMenu(f.contextMenu, root)
	}
	return core.WithSemantics(sem.Build(), core.OnKeyDown(f.keyDown, root))
}

func (f *treeFrame[T]) rowExtent(item T) float32 {
	height := f.rowHeight
	if f.rowHeightAt != nil {
		if h := sanitizeFinite(f.rowHeightAt(item)); h > 0 {
			height = h
		}
	}
	return height + f.gap
}

func (f *treeFrame[T]) extent(i int) float32 {
	return f.rowExtent(f.proj.rows[i].item)
}

func (f *treeFrame[T]) root(keyAt func(int) string) core.Element {
	cfg := f.common
	if len(f.proj.rows) == 0 && f.empty != nil {
		d := core.Div(f.empty).Focusable(f.focusable).Disabled(f.disabled)
		return applyRootVisual(d, listRootStyle, cfg)
	}
	var dataVersion uint64
	if f.version != 0 {
		dataVersion = mixTreeVersion(f.version, f.proj.structureHash, f.rowHeight, f.gap)
	}
	spec := core.VirtualScrollSpec{
		Controller:  f.controller,
		Chain:       f.chain,
		ScrollbarY:  f.visibility,
		PinFocused:  true,
		ItemCount:   len(f.proj.rows),
		DataVersion: dataVersion,
		Overscan:    f.overscan,
		OnScroll:    f.onScroll,
		ItemKey:     keyAt,
		BuildItem:   f.buildItem,
	}
	if f.rowHeightAt == nil {
		spec.ItemExtent = f.rowHeight + f.gap
	} else {
		spec.ItemExtentAt = f.extent
	}
	vs := core.VirtualScroll(spec).Focusable(f.focusable).Disabled(f.disabled).
		ID(cfg.ident.id).Ref(cfg.ident.ref).Style(listRootStyle).Style(cfg.styles...)
	if cfg.ident.private {
		vs.Private()
	}
	if cfg.hasPaint {
		vs.Paint(cfg.paint)
	}
	return vs
}

func (f *treeFrame[T]) canDoubleClickExpand(branch bool) bool {
	return f.expandOnDoubleClick && f.canExpand() && branch
}

func (f *treeFrame[T]) buildDisclosure(i int, key string, meta treeRowMeta, rowEnabled bool) core.Element {
	if !meta.branch {
		return core.WithSemantics(hiddenSem, core.Div().Style(treeLeafSpacerStyle))
	}
	// Use prebuilt rotated-border styles instead of core.Canvas/NewPath to preserve 0 allocs/op on steady scroll.
	var chevronStyle core.Style
	switch {
	case meta.open:
		chevronStyle = treeChevronDownStyle
	case f.dir == core.LayoutDirectionRightToLeft:
		chevronStyle = treeChevronLeftStyle
	default:
		chevronStyle = treeChevronRightStyle
	}
	icon := core.WithSemantics(hiddenSem, core.IgnorePointer(core.Div().Style(chevronStyle)))
	arrow := core.Div(icon)
	if id := f.common.ident.id; id != "" {
		arrow.ID(id + "-disclosure-" + key)
	}
	if rowEnabled && f.canExpand() {
		arrow.Style(treeDisclosureInteractiveStyle).OnClick(func(cx *core.Cx) {
			f.component.lastPointerMods = 0
			proj := f.component.projection.Peek()
			idx := proj.view().resolveKeyIndex(key, i)
			if idx >= 0 && proj.meta[idx].branch {
				f.applyExpand(cx, proj.rows[idx].key, !proj.meta[idx].open)
			}
		})
	} else {
		arrow.Style(treeDisclosureStyle)
	}
	return core.WithSemantics(hiddenSem, arrow)
}

func (f *treeFrame[T]) buildItem(vc *core.VirtualScrollContext, i int) core.Element {
	row := f.proj.rows[i]
	meta := f.proj.meta[i]
	rowEnabled := !meta.disabled && !f.disabled
	selected := f.selected.Contains(row.key)

	// Height is solely governed by VirtualScroll tight-box sizing (never call
	// RowHeightAt or set explicit Height here).
	style := core.NewStyle().
		Row().
		AlignItems(core.Center).
		PaddingStart(float32(meta.level-1) * f.indent).
		PaddingBottom(f.gap)
	if f.dividers && i+1 < len(f.proj.rows) {
		style.BorderBottomWidth(1).BorderColor(core.ColorBorder)
	}
	if selected {
		style.Background(core.ColorSelection)
	}

	var partFlags core.PartStyleFlags
	if selected {
		partFlags |= core.PartSelected | core.PartNoSelectedBaseHover
	}
	if rowEnabled && i == f.active {
		partFlags |= core.PartHighlighted
	}
	if !rowEnabled {
		partFlags |= core.PartSkipHoverActive
	}
	if f.disabled {
		partFlags |= core.PartSkipDisabled
	}
	partStyle := core.PreparePartStyle(core.PartStyle{}, f.rowStyle, partFlags)

	disclosure := f.buildDisclosure(i, row.key, meta, rowEnabled)
	var inner core.Element
	if f.row != nil {
		inner = f.row(vc.Cx(), row.item)
	} else {
		inner = core.Div()
	}
	content := core.Div(inner).Style(treeContentStyle)

	d := core.Div(disclosure, content).Style(style.Build(), partStyle).Disabled(meta.disabled)
	if id := f.common.ident.id; id != "" {
		d.ID(id + "-row-" + row.key)
	}
	if i == f.active {
		d.Ref(f.component.activeRef)
	}

	sem := core.NewSemantics().
		Role(core.RoleTreeItem).
		Level(int(meta.level)).
		Index(int(meta.setIndex)).
		Count(int(meta.setCount))
	if meta.branch {
		sem.Expanded(meta.open)
	}
	if f.mode != SelectionModeNone {
		sem.Selected(selected)
	}
	if rowEnabled {
		f.bindRow(d, sem, i, row.key, meta.branch)
	}
	return core.WithSemantics(sem.Build(), d)
}

func (f *treeFrame[T]) bindRow(d *core.DivElement, sem *core.SemanticsBuilder, i int, key string, branch bool) {
	if f.navigable() {
		d.OnPointer(f.pointer).OnClick(func(cx *core.Cx) {
			mods := f.component.lastPointerMods
			f.component.lastPointerMods = 0
			a := f.interaction()
			if idx := a.view.resolveKeyIndex(key, i); idx >= 0 {
				f.pick(cx, a, idx, mods)
			}
		})
	}
	if f.activate != nil || f.canDoubleClickExpand(branch) {
		d.OnDoubleClick(func(cx *core.Cx) {
			proj := f.component.projection.Peek()
			idx := proj.view().resolveKeyIndex(key, i)
			if idx < 0 {
				return
			}
			if f.canDoubleClickExpand(proj.meta[idx].branch) {
				f.applyExpand(cx, proj.rows[idx].key, !proj.meta[idx].open)
				return
			}
			if f.activate != nil {
				r := proj.rows[idx]
				f.activate(cx, r.key, r.item)
			}
		})
	}
	if branch {
		if f.canExpand() {
			sem.OnExpand(func(cx *core.Cx, want bool) {
				proj := f.component.projection.Peek()
				idx := proj.view().resolveKeyIndex(key, i)
				if idx >= 0 && proj.meta[idx].branch && proj.meta[idx].open != want {
					f.applyExpand(cx, proj.rows[idx].key, want)
				}
			})
		} else if f.navigable() {
			// Controlled read-only expanded branch with an interactive row (hasAct == true):
			// register a no-op OnExpand to intercept core's activate fallback (FOLLOWUPS #159).
			sem.OnExpand(func(_ *core.Cx, want bool) {
				_ = want
			})
		}
	}
	if f.mode != SelectionModeNone {
		sem.OnSelect(func(cx *core.Cx, want bool) {
			f.selectItem(cx, i, key, want)
		})
	}
	if f.activate != nil {
		sem.OnActivate(func(cx *core.Cx) {
			proj := f.component.projection.Peek()
			if idx := proj.view().resolveKeyIndex(key, i); idx >= 0 {
				r := proj.rows[idx]
				f.activate(cx, r.key, r.item)
			}
		})
	} else if f.navigable() {
		sem.OnActivate(func(cx *core.Cx) {
			a := f.interaction()
			if idx := a.view.resolveKeyIndex(key, i); idx >= 0 {
				f.pick(cx, a, idx, core.ModifierNone)
			}
		})
	}
	if f.itemMenu != nil {
		d.OnContextMenu(func(cx *core.Cx, ev core.ContextMenuEvent) bool {
			if ev.Source == core.ContextMenuKeyboard {
				return false
			}
			proj := f.component.projection.Peek()
			idx := proj.view().resolveKeyIndex(key, i)
			if idx < 0 {
				return false
			}
			r := proj.rows[idx]
			return f.itemMenu(cx, r.key, r.item, ev)
		})
	}
}

func (f *treeFrame[T]) pointer(_ *core.Cx, ev core.PointerEvent) bool {
	if ev.Phase == core.PointerUp && ev.Button == core.PointerButtonPrimary {
		f.component.lastPointerMods = ev.Modifiers
	}
	if ev.Phase == core.PointerCancel {
		f.component.lastPointerMods = 0
	}
	return false
}

func (f *treeFrame[T]) contextMenu(cx *core.Cx, ev core.ContextMenuEvent) bool {
	if f.disabled {
		return false
	}
	if ev.Source == core.ContextMenuKeyboard && f.itemMenu != nil {
		a := f.interaction()
		if i := a.activeIndex(); i >= 0 {
			r := a.proj.rows[i]
			if f.itemMenu(cx, r.key, r.item, ev) {
				return true
			}
		}
	}
	return f.onMenu != nil && f.onMenu(cx, ev)
}

type treeInteraction[T any] struct {
	selectionEngine
	state   treeSelectState
	proj    *treeProjection[T]
	view    collectionView
	current Selection
}

func (f *treeFrame[T]) interaction() treeInteraction[T] {
	proj := f.component.projection.Peek()
	v := proj.view()
	st := f.component.selectState.Peek()
	sel := f.effectiveSelection(v, st.selection)
	return treeInteraction[T]{
		selectionEngine: st.selectionEngine,
		state:           st,
		proj:            proj,
		view:            v,
		current:         sel,
	}
}

func (a treeInteraction[T]) activeIndex() int {
	idx, _ := resolveTreeActiveIndex(a.proj, a.state, a.current)
	return idx
}

func (f *treeFrame[T]) commitSelection(cx *core.Cx, a treeInteraction[T], next Selection, scrollIdx int) {
	state := f.component.selectState.Peek()
	changed := !next.Equal(a.current)
	if changed && !f.hasSelection {
		state.selection = next
	}
	validScroll := scrollIdx >= 0 && scrollIdx < len(a.proj.rows)
	if validScroll {
		state.selectionEngine = a.selectionEngine
		if wantPath := a.proj.ancestorPath(scrollIdx); !treeKeyPathEqual(state.activeAncestors, wantPath) {
			state.activeAncestors = wantPath
		}
	}
	f.component.selectState.Set(state)
	if validScroll {
		f.controller.ScrollToIndex(cx, scrollIdx, core.ScrollOptions{})
	}
	if changed && f.onChange != nil {
		f.onChange(cx, next)
	}
}

func (f *treeFrame[T]) selectItem(cx *core.Cx, i int, key string, want bool) {
	a := f.interaction()
	idx := a.view.resolveKeyIndex(key, i)
	if idx < 0 {
		return
	}
	if f.mode == SelectionModeSingle {
		if want {
			next := a.pickOnly(a.view, idx)
			f.commitSelection(cx, a, next, idx)
		}
		return
	}
	a.move(a.view, idx)
	next := a.current
	if want {
		next = next.With(a.activeKey)
	} else {
		next = next.Without(a.activeKey)
	}
	f.commitSelection(cx, a, next, idx)
}

func (f *treeFrame[T]) pick(cx *core.Cx, a treeInteraction[T], i int, mods core.Modifiers) {
	next := a.current
	multiple := f.mode == SelectionModeMultiple
	switch {
	case f.mode == SelectionModeNone:
		a.move(a.view, i)
	case multiple && mods.Shift():
		next = a.pickRange(a.view, a.activeIndex(), i)
	case multiple && mods.Contains(primaryMod):
		next = a.pickToggle(a.view, i, a.current)
	default:
		next = a.pickOnly(a.view, i)
	}
	f.commitSelection(cx, a, next, i)
}

func (f *treeFrame[T]) reconcileAfterLocalExpand(cx *core.Cx) {
	proj := f.component.projection.Peek()
	st := f.component.selectState.Peek()
	sel := f.effectiveSelection(proj.view(), st.selection)
	next, scrollIdx, changed := reconcileActiveCursor(proj, st, sel, f.tracksActive())
	if !changed {
		return
	}
	f.component.selectState.Set(next)
	if scrollIdx >= 0 {
		f.controller.ScrollToIndex(cx, scrollIdx, core.ScrollOptions{})
	}
}

func (f *treeFrame[T]) applyExpand(cx *core.Cx, key string, open bool) {
	if !f.canExpand() {
		return
	}
	if !f.hasExpanded {
		cur := f.component.expandState.Peek().expanded
		nextSet, changed := cur.withSet(key, open)
		if !changed {
			return
		}
		f.component.expandState.Set(treeExpandState{expanded: nextSet})
		f.reconcileAfterLocalExpand(cx)
	}
	if f.onExpand != nil {
		f.onExpand(cx, key, open)
	}
}

func (f *treeFrame[T]) expandSiblings(cx *core.Cx, a treeInteraction[T], active int) {
	parentIdx := a.proj.meta[active].parent
	var inlineBuf [inlineExpandBatchCap]string
	inlineLen := 0
	var spill []string
	for i, m := range a.proj.meta {
		if m.parent != parentIdx || !m.branch || m.open || m.disabled {
			continue
		}
		key := a.proj.rows[i].key
		if spill != nil {
			spill = append(spill, key)
		} else if inlineLen < inlineExpandBatchCap {
			inlineBuf[inlineLen] = key
			inlineLen++
		} else {
			spill = make([]string, inlineExpandBatchCap+1, inlineExpandBatchCap*2)
			copy(spill, inlineBuf[:])
			spill[inlineExpandBatchCap] = key
		}
	}
	keys := inlineBuf[:inlineLen]
	if spill != nil {
		keys = spill
	}
	if len(keys) == 0 {
		return
	}
	if !f.hasExpanded {
		cur := f.component.expandState.Peek().expanded
		if nextSet, changed := cur.withAdded(keys); changed {
			f.component.expandState.Set(treeExpandState{expanded: nextSet})
			f.reconcileAfterLocalExpand(cx)
		}
	}
	if f.onExpand != nil {
		for _, k := range keys {
			f.onExpand(cx, k, true)
		}
	}
}

func isExpandSiblingsKey(ev core.KeyEvent) bool {
	return (ev.Text == "*" || (ev.Text == "" && ev.Key == "*")) && ev.Modifiers&^core.ModifierShift == 0
}

func (f *treeFrame[T]) keyDown(cx *core.Cx, ev core.KeyEvent) bool {
	if f.disabled {
		return false
	}
	if f.onKey != nil && f.onKey(cx, ev) {
		return true
	}
	if !f.navigable() || cx.FocusedNode() != ev.Target {
		return false
	}
	if ev.Key == "a" && ev.Modifiers == primaryMod && f.mode == SelectionModeMultiple {
		if !ev.Repeat {
			a := f.interaction()
			next := a.view.selectionBetween(0, a.view.count-1)
			f.commitSelection(cx, a, next, -1)
		}
		return true
	}
	a := f.interaction()
	active := a.activeIndex()
	if active < 0 {
		return false
	}
	if isExpandSiblingsKey(ev) && f.canExpand() {
		if !ev.Repeat {
			f.expandSiblings(cx, a, active)
		}
		return true
	}
	if ev.Modifiers == core.ModifierNone && f.navigateHorizontal(cx, a, active, ev) {
		return true
	}
	if f.navigateVertical(cx, a, active, ev) {
		return true
	}
	if ev.Key == core.KeyEnter && f.activate != nil {
		if !ev.Repeat {
			r := a.proj.rows[active]
			f.activate(cx, r.key, r.item)
		}
		return true
	}
	if ev.Key == core.KeySpace && ev.Repeat {
		return true
	}
	if f.typeahead != nil && f.component.search.input(cx, ev) {
		i := f.component.search.find(a.view, active, func(i int) string {
			return f.typeahead(a.proj.rows[i].item)
		})
		if i >= 0 {
			f.pick(cx, a, i, core.ModifierNone)
		}
		return true
	}
	if ev.Key == core.KeySpace && f.mode != SelectionModeNone {
		f.pick(cx, a, active, ev.Modifiers|primaryMod)
		return true
	}
	return false
}

func (f *treeFrame[T]) navigateHorizontal(cx *core.Cx, a treeInteraction[T], active int, ev core.KeyEvent) bool {
	key := logicalHorizontalKey(cx.LayoutDirection(), ev.Key)
	m := a.proj.meta[active]
	switch key {
	case core.KeyRight:
		if m.branch && !m.open && f.canExpand() {
			if !ev.Repeat {
				f.applyExpand(cx, a.proj.rows[active].key, true)
			}
			return true
		}
		if m.branch && m.open {
			for j := active + 1; j < len(a.proj.meta) && a.proj.meta[j].level > m.level; j++ {
				if !a.proj.meta[j].disabled {
					f.pick(cx, a, j, core.ModifierNone)
					break
				}
			}
		}
		return true
	case core.KeyLeft:
		if m.branch && m.open && f.canExpand() {
			if !ev.Repeat {
				f.applyExpand(cx, a.proj.rows[active].key, false)
			}
			return true
		}
		for cur := m.parent; cur >= 0; cur = a.proj.meta[cur].parent {
			if !a.proj.meta[cur].disabled {
				f.pick(cx, a, int(cur), core.ModifierNone)
				break
			}
		}
		return true
	default:
		return false
	}
}

func (f *treeFrame[T]) navigateVertical(cx *core.Cx, a treeInteraction[T], active int, ev core.KeyEvent) bool {
	if ev.Repeat && (ev.Key == core.KeyHome || ev.Key == core.KeyEnd) {
		return true
	}
	v := a.view
	var i int
	switch ev.Key {
	case core.KeyHome:
		i = v.firstSelectable()
	case core.KeyEnd:
		i = v.lastSelectable()
	case core.KeyUp:
		i = v.prevSelectable(active)
	case core.KeyDown:
		i = v.nextSelectable(active)
	case core.KeyPageUp, core.KeyPageDown:
		page := max(1, int(f.controller.Info().Viewport.Height/f.rowExtent(a.proj.rows[active].item)))
		if ev.Key == core.KeyPageUp {
			i = v.prevSelectable(max(0, active-page) + 1)
			if i < 0 {
				i = v.firstSelectable()
			}
		} else {
			i = v.nextSelectable(min(v.count-1, active+page) - 1)
			if i < 0 {
				i = v.lastSelectable()
			}
		}
	default:
		return false
	}
	if i < 0 {
		return true
	}
	if primaryMod != core.ModifierCommand && ev.Modifiers == core.ModifierControl {
		a.move(v, i)
		f.commitSelection(cx, a, a.current, i)
	} else {
		f.pick(cx, a, i, ev.Modifiers&core.ModifierShift)
	}
	return true
}
