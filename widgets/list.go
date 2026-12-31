package widgets

import (
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/core"
)

var listRootStyle = core.NewStyle().SizeFull().Build()

var primaryMod = func() core.Modifiers {
	stroke, _ := core.ParseKeystroke("mod-a")
	return stroke.Modifiers
}()

// ListElement configures a virtualized vertical list. The container fills
// its parent by default. Style can override either dimension.
type ListElement[T any] struct {
	common       commonConfig
	items        []T
	source       core.ListSource[T]
	key          func(T) string
	row          func(*core.Cx, int, T) core.Element
	hasSelection bool
	hasFocusable bool
	hasLabel     bool
	rowHeight    float32
	rowHeightAt  func(index int) float32
	version      uint64
	overscan     int
	stick        bool
	controller   *core.ScrollController
	visibility   core.ScrollbarVisibility
	chain        core.ScrollChainBehavior
	onScroll     func(cx *core.Cx, info core.ScrollInfo)
	mode         SelectionMode
	selection    Selection
	initial      Selection
	onChange     func(cx *core.Cx, sel Selection)
	header       func(index int) bool
	itemDisabled func(index int) bool
	dividers     bool
	gap          float32
	empty        core.Element
	focusable    bool
	typeahead    func(T) string
	activate     func(cx *core.Cx, index int, item T)
	onKey        core.KeyHandler
	onMenu       core.ContextMenuHandler
	itemMenu     func(cx *core.Cx, index int, item T, ev core.ContextMenuEvent) bool
	role         core.SemanticRole
	label        string
	disabled     bool
}

// List builds visible rows from a slice shallow-copied by Element.
// The key function should return a stable, unique key for each item.
func List[T any](items []T, key func(T) string, row func(cx *core.Cx, index int, item T) core.Element) *ListElement[T] {
	return &ListElement[T]{items: items, key: key, row: row, role: core.RoleList}
}

// ListFrom builds visible rows from a reactive list source.
func ListFrom[T any](source core.ListSource[T], key func(T) string, row func(cx *core.Cx, index int, item T) core.Element) *ListElement[T] {
	e := List(nil, key, row)
	e.source = source
	return e
}

// RowHeight sets a uniform height in logical pixels. Nonpositive heights
// use the current control metrics.
func (e *ListElement[T]) RowHeight(height float32) *ListElement[T] {
	if e != nil {
		e.rowHeight = max(0, sanitizeFinite(height))
	}
	return e
}

// RowHeightAt sets per-row heights, overriding RowHeight while fn is non-nil.
func (e *ListElement[T]) RowHeightAt(fn func(index int) float32) *ListElement[T] {
	if e != nil {
		e.rowHeightAt = fn
	}
	return e
}

// DataVersion controls variable-height cache invalidation. Zero follows the
// ListFrom source version or rescans on reconciliation for slices.
func (e *ListElement[T]) DataVersion(version uint64) *ListElement[T] {
	if e != nil {
		e.version = version
	}
	return e
}

// Overscan sets the number of extra rows rendered on each side of the viewport.
func (e *ListElement[T]) Overscan(count int) *ListElement[T] {
	if e != nil {
		e.overscan = count
	}
	return e
}

// StickToBottom keeps a bottom-aligned list at the bottom as it grows.
func (e *ListElement[T]) StickToBottom(enabled bool) *ListElement[T] {
	if e != nil {
		e.stick = enabled
	}
	return e
}

// Controller attaches a scroll controller. Nil restores the internal controller.
func (e *ListElement[T]) Controller(ctrl *core.ScrollController) *ListElement[T] {
	if e != nil {
		e.controller = ctrl
	}
	return e
}

// ScrollbarVisibility sets vertical scrollbar visibility.
func (e *ListElement[T]) ScrollbarVisibility(vis core.ScrollbarVisibility) *ListElement[T] {
	if e != nil {
		e.visibility = vis
	}
	return e
}

// ScrollChain sets scroll propagation at the list boundaries.
func (e *ListElement[T]) ScrollChain(chain core.ScrollChainBehavior) *ListElement[T] {
	if e != nil {
		e.chain = chain
	}
	return e
}

// OnScroll handles scroll updates.
func (e *ListElement[T]) OnScroll(fn func(cx *core.Cx, info core.ScrollInfo)) *ListElement[T] {
	if e != nil {
		e.onScroll = fn
	}
	return e
}

// SelectionMode enables single or multiple selection. Unknown modes disable selection.
// In multiple mode, Mod+A returns SelectionAll in O(1) without scanning keys
// when neither SectionHeaders nor ItemDisabled is set. Row filters require an
// explicit selection over current items to exclude headers and disabled rows.
func (e *ListElement[T]) SelectionMode(mode SelectionMode) *ListElement[T] {
	if e != nil {
		e.mode = mode
	}
	return e
}

// Selection controls the selected keys. Edits are proposed through OnSelectionChange.
func (e *ListElement[T]) Selection(sel Selection) *ListElement[T] {
	if e != nil {
		e.selection, e.hasSelection = sel, true
	}
	return e
}

// DefaultSelection sets the initial uncontrolled selection. Single mode
// keeps at most one key in list order.
func (e *ListElement[T]) DefaultSelection(sel Selection) *ListElement[T] {
	if e != nil {
		e.initial = sel
	}
	return e
}

// OnSelectionChange receives user changes. Accessibility selection replaces
// the single key on select. In multiple mode select adds a key and deselect
// removes it.
func (e *ListElement[T]) OnSelectionChange(fn func(cx *core.Cx, sel Selection)) *ListElement[T] {
	if e != nil {
		e.onChange = fn
	}
	return e
}

// SectionHeaders marks headings omitted from navigation, selection and item counts.
func (e *ListElement[T]) SectionHeaders(isHeader func(index int) bool) *ListElement[T] {
	if e != nil {
		e.header = isHeader
	}
	return e
}

// ItemDisabled marks rows unavailable for interaction.
func (e *ListElement[T]) ItemDisabled(isDisabled func(index int) bool) *ListElement[T] {
	if e != nil {
		e.itemDisabled = isDisabled
	}
	return e
}

// Dividers draws a separator between adjacent rows.
func (e *ListElement[T]) Dividers(show bool) *ListElement[T] {
	if e != nil {
		e.dividers = show
	}
	return e
}

// Gap reserves extra space after each row.
func (e *ListElement[T]) Gap(px float32) *ListElement[T] {
	if e != nil {
		e.gap = max(0, sanitizeFinite(px))
	}
	return e
}

// Empty sets a single replacement element for an empty list.
func (e *ListElement[T]) Empty(el core.Element) *ListElement[T] {
	if e != nil {
		e.empty = el
	}
	return e
}

// Focusable overrides the default focus behavior for the container.
func (e *ListElement[T]) Focusable(focusable bool) *ListElement[T] {
	if e != nil {
		e.focusable, e.hasFocusable = focusable, true
	}
	return e
}

// Typeahead enables case-insensitive prefix navigation with a one-second timeout.
func (e *ListElement[T]) Typeahead(fn func(T) string) *ListElement[T] {
	if e != nil {
		e.typeahead = fn
	}
	return e
}

// OnActivate handles Enter, double clicks and accessibility activation.
func (e *ListElement[T]) OnActivate(fn func(cx *core.Cx, index int, item T)) *ListElement[T] {
	if e != nil {
		e.activate = fn
	}
	return e
}

// OnKeyDown runs before built-in navigation. Returning true consumes the key.
func (e *ListElement[T]) OnKeyDown(fn core.KeyHandler) *ListElement[T] {
	if e != nil {
		e.onKey = fn
	}
	return e
}

// OnContextMenu handles context requests left unhandled by a row.
func (e *ListElement[T]) OnContextMenu(fn core.ContextMenuHandler) *ListElement[T] {
	if e != nil {
		e.onMenu = fn
	}
	return e
}

// OnItemContextMenu handles pointer requests on a row and keyboard requests
// on the active row. Opening a menu leaves selection unchanged.
func (e *ListElement[T]) OnItemContextMenu(fn func(cx *core.Cx, index int, item T, ev core.ContextMenuEvent) bool) *ListElement[T] {
	if e != nil {
		e.itemMenu = fn
	}
	return e
}

// Role sets the container's accessibility role, defaulting to core.RoleList.
func (e *ListElement[T]) Role(role core.SemanticRole) *ListElement[T] {
	if e != nil {
		e.role = role
	}
	return e
}

// Label sets the accessible label.
func (e *ListElement[T]) Label(label string) *ListElement[T] {
	if e != nil {
		e.label, e.hasLabel = label, true
	}
	return e
}

// Disabled disables the container and its descendants.
func (e *ListElement[T]) Disabled(disabled bool) *ListElement[T] {
	if e != nil {
		e.disabled = disabled
	}
	return e
}

// Style appends custom styles onto the list root.
func (e *ListElement[T]) Style(styles ...core.Style) *ListElement[T] {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the list root.
func (e *ListElement[T]) Paint(b core.PaintBindings) *ListElement[T] {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the list root node.
func (e *ListElement[T]) Ref(r *core.Ref) *ListElement[T] {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the list root as privacy-sensitive.
func (e *ListElement[T]) Private() *ListElement[T] {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the list root. Row wrappers derive
// the fixed ID id + "-row-<index>" for accessibility and Agent PerformAction.
func (e *ListElement[T]) ID(id string) *ListElement[T] {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the list shell.
func (e *ListElement[T]) ScopeID(scope string) *ListElement[T] {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the list shell.
func (e *ListElement[T]) Key(key string) *ListElement[T] {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the list shell.
func (e *ListElement[T]) GlobalKey(key core.GlobalKey) *ListElement[T] {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

// Element freezes the configuration and mounts the list.
func (e *ListElement[T]) Element() core.Element {
	if e == nil {
		return nil
	}
	p := *e
	p.items = slices.Clone(e.items)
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
	return applyMountedIdentity(core.MountWith(&p, newListComponent[T]), p.common.ident)
}

func (e *ListElement[T]) navigable() bool {
	return e.mode != SelectionModeNone || e.activate != nil || e.typeahead != nil
}

type listState struct {
	selectionEngine
	selection Selection
}

type listComponent[T any] struct {
	props           core.ReadSource[*ListElement[T]]
	state           *core.State[listState]
	activeRef       *core.Ref
	fallback        *core.ScrollController
	search          typeaheadState
	lastPointerMods core.Modifiers
}

func newListComponent[T any](_ *core.InitContext, props core.ReadSource[*ListElement[T]]) *listComponent[T] {
	var initial listState
	initial.activeHint, initial.anchorHint = -1, -1
	if p := props.Peek(); !p.hasSelection {
		initial.selection = p.initial
	}
	return &listComponent[T]{
		props: props, state: core.NewState(initial),
		activeRef: core.NewRef(), fallback: core.NewScrollController(),
	}
}

func (c *listComponent[T]) OnUnmount() { c.search.stop() }

// listFrame holds derived values for one spec. Only event handlers update
// component state.
type listFrame[T any] struct {
	*ListElement[T]
	component *listComponent[T]
	count     int
	headers   []int
	active    int
	selected  Selection
}

func (p *ListElement[T]) item(rc core.ReadContext, i int) T {
	if p.source == nil {
		return p.items[i]
	}
	if rc == nil {
		return p.source.PeekAt(i)
	}
	return p.source.At(rc, i)
}

func (p *ListElement[T]) selectable(i int) bool {
	if p.header != nil && p.header(i) {
		return false
	}
	return p.itemDisabled == nil || !p.itemDisabled(i)
}

func (p *ListElement[T]) view(rc core.ReadContext) collectionView {
	count := len(p.items)
	if p.source != nil {
		if rc == nil {
			count = p.source.PeekLen()
		} else {
			count = p.source.Len(rc)
		}
	}
	return collectionView{
		count: count, keyAt: func(i int) string { return p.key(p.item(rc, i)) },
		selectable: p.selectable, hasUnselectable: p.header != nil || p.itemDisabled != nil,
	}
}

func (p *ListElement[T]) effectiveSelection(v collectionView, local Selection) Selection {
	if p.mode == SelectionModeNone {
		return SelectionNone()
	}
	if p.hasSelection {
		local = p.selection
	}
	if p.mode != SelectionModeSingle || local.IsEmpty() {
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

func (c *listComponent[T]) Build(cx *core.Cx) core.Element {
	p := *c.props.Get(cx)
	state := c.state.Get(cx)
	v := p.view(cx)
	if p.source != nil {
		version := p.source.Version(cx)
		if p.version == 0 {
			p.version = version
		}
	}
	if p.rowHeight <= 0 {
		p.rowHeight = resolveControlMetrics(cx.Theme(), cx.ControlSize(), cx.TextScale()).minHeight
	}
	if p.controller == nil {
		p.controller = c.fallback
	}
	f := &listFrame[T]{ListElement: &p, component: c, count: v.count, active: -1}
	f.selected = p.effectiveSelection(v, state.selection)
	if p.navigable() || p.itemMenu != nil {
		f.active = state.resolveActiveIndex(v, f.selected)
	}
	if p.header != nil {
		for i := range v.count {
			if p.header(i) {
				f.headers = append(f.headers, i)
			}
		}
	}
	sem := core.NewSemantics().Role(p.role).Count(v.count - len(f.headers))
	if p.hasLabel {
		sem.Label(p.label)
	}
	if p.mode == SelectionModeMultiple {
		sem.Multiselectable(true)
	}
	if f.active >= 0 {
		sem.ActiveDescendant(c.activeRef)
	}
	// VirtualScroll plans ItemKey in the build phase, where PeekAt is forbidden.
	root := f.root(v.keyAt)
	if p.itemMenu != nil || p.onMenu != nil {
		root = core.OnContextMenu(f.contextMenu, root)
	}
	return core.WithSemantics(sem.Build(), core.OnKeyDown(f.keyDown, root))
}

func (f *listFrame[T]) extent(i int) float32 {
	height := f.rowHeight
	if f.rowHeightAt != nil {
		if h := sanitizeFinite(f.rowHeightAt(i)); h > 0 {
			height = h
		}
	}
	return height + f.gap
}

func (f *listFrame[T]) root(keyAt func(int) string) core.Element {
	cfg := f.common
	if f.count == 0 && f.empty != nil {
		d := core.Div(f.empty).Focusable(f.focusable).Disabled(f.disabled)
		return applyRootVisual(d, listRootStyle, cfg)
	}
	spec := core.VirtualScrollSpec{
		Controller: f.controller, Chain: f.chain, ScrollbarY: f.visibility,
		StickToBottom: f.stick, PinFocused: true, ItemCount: f.count,
		DataVersion: f.version, Overscan: f.overscan, OnScroll: f.onScroll,
		ItemKey:   keyAt,
		BuildItem: f.buildItem,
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

func (f *listFrame[T]) buildItem(vc *core.VirtualScrollContext, i int) core.Element {
	item := f.item(vc, i)
	content := f.row(vc.Cx(), i, item)
	before, header := slices.BinarySearch(f.headers, i)
	disabled := !header && f.itemDisabled != nil && f.itemDisabled(i)
	selected := !header && f.selected.Contains(f.key(item))
	style := core.NewStyle().PaddingBottom(f.gap)
	if f.dividers && i+1 < f.count {
		style.BorderBottomWidth(1).BorderColor(core.ColorBorder)
	}
	if selected {
		style.Background(core.ColorSelection)
	}
	d := core.Div(content).Style(style.Build()).Disabled(disabled)
	// Give semantic actions an address when the caller identified the list.
	if id := f.common.ident.id; id != "" {
		d.ID(id + "-row-" + strconv.Itoa(i))
	}
	if i == f.active {
		d.Ref(f.component.activeRef)
	}
	sem := core.NewSemantics()
	if header {
		return core.WithSemantics(sem.Role(core.RoleHeading).Build(), d)
	}
	sem.Index(i - before)
	if f.mode != SelectionModeNone || f.activate != nil {
		sem.Role(core.RoleRow)
	} else {
		sem.Role(core.RoleListItem)
	}
	if f.mode != SelectionModeNone {
		sem.Selected(selected)
	}
	if !disabled && !f.disabled {
		f.bindRow(d, sem, i, f.key(item))
	}
	return core.WithSemantics(sem.Build(), d)
}

func (f *listFrame[T]) bindRow(d *core.DivElement, sem *core.SemanticsBuilder, i int, key string) {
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
	if f.mode != SelectionModeNone {
		sem.OnSelect(func(cx *core.Cx, want bool) { f.selectItem(cx, i, key, want) })
	}
	if f.activate != nil {
		activate := func(cx *core.Cx) {
			if idx := f.view(nil).resolveKeyIndex(key, i); idx >= 0 {
				f.activate(cx, idx, f.item(nil, idx))
			}
		}
		d.OnDoubleClick(activate)
		sem.OnActivate(activate)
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
			idx := f.view(nil).resolveKeyIndex(key, i)
			if idx < 0 {
				return false
			}
			return f.itemMenu(cx, idx, f.item(nil, idx), ev)
		})
	}
}

func (f *listFrame[T]) pointer(_ *core.Cx, ev core.PointerEvent) bool {
	if ev.Phase == core.PointerUp && ev.Button == core.PointerButtonPrimary {
		f.component.lastPointerMods = ev.Modifiers
	}
	if ev.Phase == core.PointerCancel {
		f.component.lastPointerMods = 0
	}
	return false
}

func (f *listFrame[T]) contextMenu(cx *core.Cx, ev core.ContextMenuEvent) bool {
	if f.disabled {
		return false
	}
	if ev.Source == core.ContextMenuKeyboard && f.itemMenu != nil {
		i := f.interaction().activeIndex()
		if i >= 0 && f.itemMenu(cx, i, f.item(nil, i), ev) {
			return true
		}
	}
	return f.onMenu != nil && f.onMenu(cx, ev)
}

type listInteraction struct {
	selectionEngine
	view    collectionView
	current Selection
}

func (f *listFrame[T]) interaction() listInteraction {
	v := f.view(nil)
	state := f.component.state.Peek()
	sel := f.effectiveSelection(v, state.selection)
	return listInteraction{state.selectionEngine, v, sel}
}

// Defer cursor resolution so select-all never scans for a stale key.
func (a listInteraction) activeIndex() int {
	return a.resolveActiveIndex(a.view, a.current)
}

func (f *listFrame[T]) commit(cx *core.Cx, a listInteraction, next Selection, index int) {
	state := f.component.state.Peek()
	state.selectionEngine = a.selectionEngine
	changed := !next.Equal(a.current)
	if changed && !f.hasSelection {
		state.selection = next
	}
	f.component.state.Set(state)
	if index >= 0 {
		f.controller.ScrollToIndex(cx, index, core.ScrollOptions{})
	}
	if changed && f.onChange != nil {
		f.onChange(cx, next)
	}
}

func (f *listFrame[T]) selectItem(cx *core.Cx, i int, key string, want bool) {
	a := f.interaction()
	idx := a.view.resolveKeyIndex(key, i)
	if idx < 0 {
		return
	}
	if f.mode == SelectionModeSingle {
		if want {
			next := a.pickOnly(a.view, idx)
			f.commit(cx, a, next, idx)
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
	f.commit(cx, a, next, idx)
}

func (f *listFrame[T]) pick(cx *core.Cx, a listInteraction, i int, mods core.Modifiers) {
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
	f.commit(cx, a, next, i)
}

func (f *listFrame[T]) keyDown(cx *core.Cx, ev core.KeyEvent) bool {
	if f.disabled {
		return false
	}
	if f.onKey != nil && f.onKey(cx, ev) {
		return true
	}
	if !f.navigable() {
		return false
	}
	if ev.Key == "a" && ev.Modifiers == primaryMod && f.mode == SelectionModeMultiple {
		if cx.FocusedNode() != ev.Target {
			return false
		}
		if !ev.Repeat {
			a := f.interaction()
			f.commit(cx, a, a.view.selectAll(), -1)
		}
		return true
	}
	a := f.interaction()
	active := a.activeIndex()
	if active < 0 {
		return false
	}
	if f.navigate(cx, a, active, ev) {
		return true
	}
	// Core retargets ev.Target at each bubble step. Check committed focus too.
	if cx.FocusedNode() != ev.Target {
		return false
	}
	if ev.Key == core.KeyEnter && f.activate != nil {
		if !ev.Repeat {
			f.activate(cx, active, f.item(nil, active))
		}
		return true
	}
	if ev.Key == core.KeySpace && ev.Repeat {
		return true
	}
	if f.typeahead != nil && f.component.search.input(cx, ev) {
		i := f.component.search.find(a.view, active, func(i int) string { return f.typeahead(f.item(nil, i)) })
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

func (f *listFrame[T]) navigate(cx *core.Cx, a listInteraction, active int, ev core.KeyEvent) bool {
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
		page := max(1, int(f.controller.Info().Viewport.Height/f.extent(active)))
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
		f.commit(cx, a, a.current, i)
	} else {
		f.pick(cx, a, i, ev.Modifiers&core.ModifierShift)
	}
	return true
}
