package ui

import (
	"runtime"
	"slices"
)

// Roles of Tabs. RoleTabPanel is for the panel the application shows for
// the selected tab.
const (
	RoleTabList  Role = "tablist"
	RoleTab      Role = "tab"
	RoleTabPanel Role = "tabpanel"
)

type tabsParts struct {
	tab         PartStyle
	close       PartStyle
	tabStates   stateStyles
	closeStates stateStyles
}

// TabsElement is a tab bar. Create it with Tabs().
type TabsElement struct {
	base
	tabs     []tabItem
	selected string
	onSelect func(cx *Cx, key string)
	onClose  func(cx *Cx, key string)
	tabMenu  func(cx *Cx, key string) []MenuItem

	parts                   *tabsParts
	indicator               tabIndicatorOptions
	disableMiddleClickClose bool
}

type tabItem struct {
	key, title string
	custom     *TabElement
}

// TabElement describes one tab. Pass it to TabsElement.Add.
type TabElement struct {
	key, title string
	icon       IconSource
	content    Element
	tooltip    string
	disabled   bool
	fixed      bool
}

// Tab describes a tab for TabsElement.Add. The key is its ID within the
// bar (no '/'). The title labels the tab and its close button, and is shown
// as the tab's text unless Content is supplied.
func Tab(key, title string) *TabElement { return &TabElement{key: key, title: title} }

// Icon sets a leading icon. Pass nil (or zero value) to remove it.
func (t *TabElement) Icon(source IconSource) *TabElement {
	t.icon = normalizeIconSource(source)
	return t
}

// Content sets the display-only element shown in place of the title text.
// It replaces any previous content. Pass nil to restore the title text.
// The content inherits text color and font size and must not take input.
// The title remains the tab's semantic label.
func (t *TabElement) Content(content Element) *TabElement {
	if isNilElement(content) {
		content = nil
	}
	t.content = content
	return t
}

// Disabled prevents the user or Agent from selecting or closing this tab.
// The application can still select it through Tabs.
func (t *TabElement) Disabled(disabled bool) *TabElement { t.disabled = disabled; return t }

// Closable controls whether the tab has a close button and handles middle
// clicks. Both require TabsElement.OnClose and are enabled by default with it.
func (t *TabElement) Closable(closable bool) *TabElement { t.fixed = !closable; return t }

// Tooltip shows text after the pointer rests over the tab.
func (t *TabElement) Tooltip(text string) *TabElement { t.tooltip = text; return t }

func (*TabsElement) isElement() {}

// Tabs returns a tab bar whose selected tab has the given key. Add tabs
// with Tab or Add and handle OnSelect; like other controls it does not change
// the selection by itself. The application renders the selected tab's
// panel below the bar:
//
//	tabs := ui.Tabs("queries", v.active).OnSelect(func(cx *ui.Cx, key string) { v.active = key })
//	for _, q := range v.queries {
//		tabs.Tab(q.key, q.title)
//	}
//	col.Child(tabs, ui.Div().ID("panel").Role(ui.RoleTabPanel).Grow(1).Child(v.panel(v.active)))
//
// Clicking a tab or pressing Left/Right/Home/End while the bar has focus
// selects; Agents activate a tab to select it (Interact capability). Tabs
// that do not fit scroll horizontally (wheel or trackpad), and the
// selected tab is scrolled into view when the selection changes.
// The bar's default minimum height is Theme.ControlHeight plus 2. It grows
// to fit taller content. Set Height for a fixed height, or MinHeight(0)
// to clear the default minimum when the parent sizes the bar.
func Tabs(id, selected string) *TabsElement {
	return &TabsElement{base: base{id: id}, selected: selected}
}

// Tab appends a text tab, equivalent to Add(Tab(key, title)).
func (t *TabsElement) Tab(key, title string) *TabsElement {
	t.tabs = append(t.tabs, tabItem{key: key, title: title})
	return t
}

// Add appends tab descriptions in order.
func (t *TabsElement) Add(tabs ...*TabElement) *TabsElement {
	for _, tab := range tabs {
		if tab != nil {
			t.tabs = append(t.tabs, tabItem{key: tab.key, title: tab.title, custom: tab})
		}
	}
	return t
}

// OnSelect runs fn with the key of the tab the user selects.
func (t *TabsElement) OnSelect(fn func(cx *Cx, key string)) *TabsElement { t.onSelect = fn; return t }

// TabContextMenu gives each tab a context menu. fn receives the tab's key
// while its menu is shown. It may read current state and should have no side
// effects. An empty result consumes the request without showing a menu.
//
// Right-clicking a tab or its close button opens its menu without selecting
// the tab. Shift-F10 or Menu on the focused bar opens the selected tab's
// menu. Agents can use context_menu on either the tab or the bar.
//
// A tab disabled individually can still open its menu. A disabled bar
// suppresses its tab menus and consumes right-clicks on the tabs. The
// menu's ID is "<tabs>/<key>/menu" and item IDs are relative to it.
func (t *TabsElement) TabContextMenu(fn func(cx *Cx, key string) []MenuItem) *TabsElement {
	t.tabMenu = fn
	return t
}

// OnClose makes tabs closable unless they opt out with Closable(false).
// Closable tabs get a close button (ID "close" inside the tab) and, unless
// MiddleClickClose(false) is set, close on a middle click. While the bar has
// focus, Delete (and Backspace on macOS) closes the selected tab if it is
// closable and enabled. fn runs with the tab's key: remove the tab from your
// data and, if it was selected, select another tab, usually the one that
// followed it, else the one before it. fn can run again with a key it already
// removed (Delete pressed twice before the next frame, for example) and must
// ignore it. Tabs never changes the selection by itself. After Delete the bar
// keeps the focus while it has an enabled tab; otherwise the focus moves to the
// next focusable element after the bar, else the one before it. For an
// app-level shortcut, bind your own action (for example mod-w) that closes the
// selected tab.
func (t *TabsElement) OnClose(fn func(cx *Cx, key string)) *TabsElement { t.onClose = fn; return t }

// MiddleClickClose controls whether middle-clicking a closable tab invokes
// OnClose. It defaults to true. Setting it to false keeps the close button and
// keyboard close shortcut (Delete, and Backspace on macOS) enabled.
func (t *TabsElement) MiddleClickClose(enabled bool) *TabsElement {
	t.disableMiddleClickClose = !enabled
	return t
}

// Disabled makes the tab bar non-interactive. The bar fades as a whole: its
// tabs add no opacity of their own, though TabStyle's Disabled callback still
// applies to tabs disabled individually.
func (t *TabsElement) Disabled(disabled bool) *TabsElement { t.disabled = disabled; return t }

// Label sets the semantic label of the tab list.
func (t *TabsElement) Label(label string) *TabsElement { t.label, t.hasLabel = label, true; return t }

func (t *TabsElement) ensureParts() *tabsParts {
	if t.parts == nil {
		t.parts = &tabsParts{}
	}
	return t.parts
}

// TabStyle sets PartStyle overrides for tab shells. Base applies to all tabs,
// Selected refines the active tab after Base, Hover applies to unselected
// enabled tabs, and Disabled applies to tabs disabled individually with
// TabElement.Disabled. Interaction callbacks run on the style-only path.
func (t *TabsElement) TabStyle(style PartStyle) *TabsElement {
	if style.isZero() {
		if t.parts != nil {
			t.parts.tab, t.parts.tabStates = PartStyle{}, stateStyles{}
		}
		return t
	}
	p := t.ensureParts()
	p.tab = style
	p.tabStates = preparePartStates(style, 0)
	return t
}

// TabCloseStyle sets PartStyle overrides for each tab's close button.
// Interaction callbacks run on the style-only path.
func (t *TabsElement) TabCloseStyle(style PartStyle) *TabsElement {
	if style.isZero() {
		if t.parts != nil {
			t.parts.close, t.parts.closeStates = PartStyle{}, stateStyles{}
		}
		return t
	}
	p := t.ensureParts()
	p.close = style
	p.closeStates = preparePartStates(style, 0)
	return t
}

// TabIndicatorPosition is the edge where Tabs draws the selection indicator.
type TabIndicatorPosition uint8

const (
	TabIndicatorBottom TabIndicatorPosition = iota // default
	TabIndicatorTop
)

// TabIndicatorWidth controls which part of a tab the indicator spans.
type TabIndicatorWidth uint8

const (
	TabIndicatorFullWidth    TabIndicatorWidth = iota // default
	TabIndicatorContentWidth                          // icon and title or custom content
)

type tabIndicatorOptions struct {
	color                          Color
	thickness, radius              float32
	position                       TabIndicatorPosition
	width                          TabIndicatorWidth
	hasColor, hasThickness, hidden bool
}

// IndicatorPosition places the selection indicator at the bottom (default) or top.
func (t *TabsElement) IndicatorPosition(position TabIndicatorPosition) *TabsElement {
	t.indicator.position = position
	return t
}

// IndicatorThickness sets the indicator's thickness in logical pixels
// (default 2), limited by the tab height. Zero hides it.
func (t *TabsElement) IndicatorThickness(thickness float32) *TabsElement {
	t.indicator.thickness, t.indicator.hasThickness = max(0, thickness), true
	return t
}

// IndicatorColor sets the indicator color (default Theme.Accent).
func (t *TabsElement) IndicatorColor(color Color) *TabsElement {
	t.indicator.color, t.indicator.hasColor = color, true
	return t
}

// IndicatorWidth sets the indicator's span. Content width excludes padding
// and the close button. The default spans the whole tab.
func (t *TabsElement) IndicatorWidth(width TabIndicatorWidth) *TabsElement {
	t.indicator.width = width
	return t
}

// IndicatorRadius sets the uniform corner radius in logical pixels (default 0).
func (t *TabsElement) IndicatorRadius(radius float32) *TabsElement {
	t.indicator.radius = max(0, radius)
	return t
}

// IndicatorHidden hides or restores the indicator without changing selection.
func (t *TabsElement) IndicatorHidden(hidden bool) *TabsElement {
	t.indicator.hidden = hidden
	return t
}

// tabsState remembers which selection was last scrolled into view.
type tabsState struct {
	revealed  string
	direction LayoutDirection
}

// inherited reports whether an ancestor disables the bar.
func (t *TabsElement) lowerTabs(b *builder, scope string, inherited bool) (*DivElement, int) {
	th := b.th
	d := &DivElement{base: t.base, focusable: true}
	d.role = RoleTabList
	def := &Style{}
	def.Row().AlignItems(Stretch).Gap(2).Shrink(0).OverflowXScroll().MinHeight(th.ControlHeight + 2).
		TextColor(th.TextMuted).applyBodyDefaults(th).ScrollbarVisibilityX(ScrollbarVisibilityHidden)
	d.defaults = def
	d.defStates = stateStyles{disabled: []func(*Style){func(s *Style) { s.Opacity(0.5) }}}

	sel := -1
	for i, tab := range t.tabs {
		if tab.key == t.selected {
			sel = i
		}
	}
	onSelect, onClose, tabs, barID := t.onSelect, t.onClose, t.tabs, t.id
	pick := func(cx *Cx, i int) {
		if onSelect != nil && i != sel && !tabs[i].disabled() {
			onSelect(cx, tabs[i].key)
		}
	}
	d.onKeyDown = func(cx *Cx, e KeyEvent) bool {
		n := len(tabs)
		if e.Mods != 0 || n == 0 {
			return false
		}
		if e.Key == KeyDelete || (runtime.GOOS == "darwin" && e.Key == KeyBackspace) {
			if barID == "" || sel < 0 || onClose == nil {
				return false
			}
			fullID := joinID(scope, barID)
			tab := tabs[sel]
			if cx.w.focus != fullID || tab.disabled() || (tab.custom != nil && tab.custom.fixed) {
				return false
			}
			cx.w.tabClose = tabCloseRecord{tabsID: fullID, tabID: joinID(fullID, tab.key)}
			onClose(cx, tab.key)
			return true
		}
		i, step := sel, 1
		switch cx.LayoutDirection().logicalHorizontalKey(e.Key) {
		case KeyLeft:
			step = -1
			if i < 0 {
				i = n
			}
		case KeyRight:
		case "home":
			i = -1
		case "end":
			i, step = n, -1
		default:
			return false
		}
		for range n {
			i = (i + step + n) % n
			if !tabs[i].disabled() {
				pick(cx, i)
				break
			}
		}
		return true
	}

	var tabPS, closePS PartStyle
	var tabStates, closeStates stateStyles
	if t.parts != nil {
		tabPS, closePS = t.parts.tab, t.parts.close
		tabStates, closeStates = t.parts.tabStates, t.parts.closeStates
	}
	id := joinID(scope, t.id)
	var normalStyle, selectedStyle Style
	if tabPS.Base != nil || (sel >= 0 && tabPS.Selected != nil) {
		normalStyle = evalPartStyle(b.w, "tab style:"+id, Style{}, tabPS.Base)
		selectedStyle = normalStyle
		if sel >= 0 {
			selectedStyle = evalPartStyle(b.w, "selected tab style:"+id, normalStyle, tabPS.Selected)
		}
	}
	normal, selected := &Style{}, &Style{}
	normal.Row().AlignItems(Center).Gap(4).PaddingStart(12).PaddingEnd(12).MaxWidth(220).
		Shrink(0).Cursor(CursorPointer)
	*selected = *normal
	selected.Background(th.Surface).TextColor(th.Text)
	var closableNormal, closableSelected, closeDef *Style
	var closeDefStates stateStyles
	var closePart preparedPartStyle
	if onClose != nil {
		base, active := *normal, *selected
		closableNormal, closableSelected = base.PaddingEnd(6), active.PaddingEnd(6)
		closeDef = &Style{}
		closeDef.Size(18).Shrink(0).Radius(th.RadiusSmall).AlignItems(Center).JustifyContent(Center)
		closeDefStates.hover = []func(*Style){func(s *Style) { s.Background(th.SurfaceActive) }}
		if !closePS.isZero() {
			closePart = preparedPartStyle{
				base:   evalPartStyle(b.w, "tab close style:"+id, Style{}, closePS.Base),
				states: closeStates,
			}
		}
	}
	hover := []func(*Style){func(s *Style) { s.Background(th.SurfaceHover).TextColor(th.Text) }}
	disabled := []func(*Style){func(s *Style) { s.Opacity(0.5).Cursor(CursorDefault) }}
	barDisabled := inherited || t.disabled
	if barDisabled {
		// The bar fades as a whole: its tabs only drop the pointer.
		disabled = []func(*Style){func(s *Style) { s.Cursor(CursorDefault) }}
	}
	tabMenu := t.tabMenu
	menuOpener := menuOpenerTab
	if barDisabled {
		menuOpener = menuOpenerBlockedTab
	}

	for i, tab := range t.tabs {
		i, key := i, tab.key
		closable := onClose != nil && (tab.custom == nil || !tab.custom.fixed)
		el := Div().ID(key).Role(RoleTab).Label(tab.title).Selected(i == sel).Disabled(tab.disabled()).
			OnClick(func(cx *Cx) { pick(cx, i) })
		el.selectRow = true // selecting a tab changes no data: Agents need Interact only
		if tabMenu != nil {
			el.ContextMenu(func(cx *Cx) []MenuItem { return tabMenu(cx, key) })
			el.menu.opener = menuOpener
		}
		if i == sel {
			el.defaults, el.style = selected, selectedStyle
			if closable {
				el.defaults = closableSelected
			}
		} else {
			el.defaults, el.style = normal, normalStyle
			if closable {
				el.defaults = closableNormal
			}
			el.defStates.hover = hover
			el.st.hover = tabStates.hover
		}
		el.st.active = tabStates.active
		el.st.focus = tabStates.focus
		if el.disabled || barDisabled {
			el.defStates.disabled = disabled
		}
		if el.disabled {
			el.st.disabled = tabStates.disabled
		}
		if custom := tab.custom; custom != nil {
			el.Tooltip(custom.tooltip)
			if custom.icon != nil {
				el.Child(Icon(custom.icon).Shrink(0))
			}
		}
		if tab.custom != nil && tab.custom.content != nil {
			content := Div().Row().AlignItems(Center).AlignSelf(Stretch).Shrink(1).MinWidth(0).
				OverflowHidden().Child(tab.custom.content)
			content.presentational = true
			el.Child(content)
		} else {
			el.Child(Text(tab.title).Truncate())
		}
		if closable {
			if !t.disableMiddleClickClose {
				el.onMiddle = func(cx *Cx) { onClose(cx, key) }
			}
			closeBtn := Div().ID("close").
				Role(RoleButton).Label(b.appStrings().CloseTab(tab.title)).
				OnClick(func(cx *Cx) { onClose(cx, key) }).
				Child(Icon(IconClose).FontSize(12))
			closeBtn.defaults = closeDef
			closeBtn.defStates = closeDefStates
			closePart.applyTo(closeBtn)
			el.Child(closeBtn)
		}
		d.children = append(d.children, el)
	}
	return d, sel
}

func (b *builder) buildTabs(e *TabsElement, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	b.noViewReuse()
	d, selected := e.lowerTabs(b, scope, disabled)
	n := b.buildDiv(d, parent, owner, scope, ts, disabled)
	if n == nil {
		return nil
	}
	if e.tabMenu != nil {
		n.menuOpener = menuOpenerTabList
	}
	if !e.indicator.hidden {
		n.decoration = decorationTabIndicator
		if e.indicator != (tabIndicatorOptions{}) {
			if b.f.tabIndicators == nil {
				b.f.tabIndicators = make(map[*nodeBuild]tabIndicatorOptions)
			}
			b.f.tabIndicators[n.nodeBuild] = e.indicator
		}
	}
	if selected >= 0 {
		b.tabReveals = append(b.tabReveals, tabReveal{bar: n, selected: e.selected})
	}
	return n
}

func (t tabItem) disabled() bool { return t.custom != nil && t.custom.disabled }

// revealTab queues a reveal after the bar's state styles and placement have resolved.
func (b *builder) revealTab(bar *node, selected string) {
	st := b.w.state(bar.id)
	ts, _ := st.comp.(*tabsState)
	if ts == nil {
		ts = &tabsState{}
		st.comp = ts
	}
	if bar.isHidden() {
		return
	}
	if ts.revealed != selected || ts.direction != bar.ts.layoutDirection {
		ts.revealed, ts.direction = selected, bar.ts.layoutDirection
		b.w.scrollAsk = append(b.w.scrollAsk, scrollRequest{id: joinID(bar.id, selected)})
	}
}

type tabReveal struct {
	bar      *node
	selected string
}

func (b *builder) flushTabReveals() {
	for _, r := range b.tabReveals {
		b.revealTab(r.bar, r.selected)
	}
	if len(b.tabReveals) != 0 {
		clear(b.tabReveals)
		b.tabReveals = b.tabReveals[:0]
	}
}

// tabCloseRecord is a tab closed with Delete (or Backspace on macOS) on the
// focused bar, resolved once at the next commit. Focus moving elsewhere
// first drops it (see setFocusID).
type tabCloseRecord struct {
	tabsID string // full ID of the bar
	tabID  string // full ID of the closed tab
}

// commitTabClose places the focus after a keyboard tab close (ADR-061 §4.4).
// The selection stays the application's: if the application kept the tab,
// nothing changes; a bar that still has an enabled tab keeps the focus;
// otherwise the focus moves to the next focus stop after the bar, else the
// one before it, else nowhere.
func (w *windowRuntime) commitTabClose(prev, f *frame, r tabCloseRecord, hostIMEs *[]pendingHostIME) {
	if w.focus != r.tabsID {
		return
	}
	var old *node
	var cellID string
	if prev != nil {
		old = prev.byID.get(r.tabsID)
		if cell := prev.gridCellOf(old, prev.modal); cell != nil {
			cellID = cell.id
		}
	}
	if old != nil && tabLayerClosed(prev, f, old) {
		// The modal or popover holding the bar closed: dropping the focus
		// lets commitModalFocus or commitPopoverFocus return it to the
		// element that opened the layer.
		w.endHostCompositionTo(w.focus, hostIMEs)
		w.setFocusID("")
		w.clearComposition()
		w.markDirty()
		return
	}
	bar := f.byID.get(r.tabsID)
	if bar != nil && (f.blocked(bar) || f.byID.get(r.tabID) != nil) {
		return // a modal covers the bar, or the application kept the tab
	}
	if bar == nil && f.modal != nil && (prev == nil || prev.modal == nil || prev.modal.id != f.modal.id) {
		return // a new modal owns the focus (commitModalFocus)
	}
	order := f.tabCloseOrder(cellID, w.toolbarFocus)
	at := -1
	if bar != nil {
		at = slices.Index(order, bar)
	}
	if at >= 0 && hasEnabledTab(bar) {
		if !w.focusVisible {
			w.focusVisible = true
			w.markDirty()
		}
		return
	}
	next := ""
	if old != nil {
		// Inside a toolbar the focus stays on one of its items, as when any
		// focused item disappears (lostToolbarFocus).
		next = recoverInRovingAncestors(prev, f, old, old)
		if next == r.tabsID {
			// The emptied bar leads its toolbar: take the item after it.
			next = ""
			if tb := f.enclosingRovingActionGroup(bar); tb != nil {
				seen := false
				f.eachToolbarItem(tb, w.toolbarFocus, func(item, _ *node) bool {
					if seen {
						next = item.id
						return false
					}
					seen = item == bar
					return true
				})
			}
		}
	}
	switch {
	case next != "":
	case at >= 0:
		if at+1 < len(order) {
			next = order[at+1].id
		} else if at > 0 {
			next = order[at-1].id
		}
	case old != nil:
		next = focusAfterLostStop(prev.tabCloseOrder(cellID, w.toolbarFocus), order, r.tabsID)
	}
	if next == "" && cellID != "" {
		next = w.lostCollectionFocus(prev, f)
	}
	if next == w.focus {
		return
	}
	w.endHostCompositionTo(w.focus, hostIMEs)
	w.setFocusID(next)
	w.clearComposition()
	w.focusVisible = next != ""
	if n := f.byID.get(next); n != nil {
		w.scrollIntoView(n)
	}
	w.markDirty()
}

// tabLayerClosed reports whether the modal or popover that held old in prev
// is gone in f.
func tabLayerClosed(prev, f *frame, old *node) bool {
	if prev.modal != nil && prev.contains(prev.modal, old) && (f.modal == nil || f.modal.id != prev.modal.id) {
		return true
	}
	for p := old; p != nil; p = prev.parent(p) {
		if p.layer != nil && p.layer.usesPopoverFocus() {
			return !f.hasOpenPopover(p.id)
		}
	}
	return false
}

func hasEnabledTab(bar *node) bool {
	for _, c := range bar.children {
		if c.role == RoleTab && !c.isHidden() && !c.disabled {
			return true
		}
	}
	return false
}

// tabCloseOrder uses the same scope as Tab, even if the bar was removed.
func (f *frame) tabCloseOrder(cellID string, toolbarFocus map[string]string) []*node {
	if cellID == "" {
		return f.focusOrderWith(toolbarFocus)
	}
	var order []*node
	if cell := f.byID.get(cellID); cell != nil && cell.gridCell() && cell.sub&subFocus != 0 {
		f.eachFocusIn(cell, rovingFilter{}, toolbarFocus, func(n *node) bool {
			order = append(order, n)
			return true
		})
	}
	return order
}

// focusAfterLostStop finds the first surviving focus stop after id in the
// old order, else the last one before it.
func focusAfterLostStop(old, order []*node, id string) string {
	at := slices.IndexFunc(old, func(n *node) bool { return n.id == id })
	if at < 0 {
		return ""
	}
	live := make(map[string]bool, len(order))
	for _, n := range order {
		live[n.id] = true
	}
	for _, n := range old[at+1:] {
		if live[n.id] {
			return n.id
		}
	}
	for i := at - 1; i >= 0; i-- {
		if live[old[i].id] {
			return old[i].id
		}
	}
	return ""
}
