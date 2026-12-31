package widgets

import (
	"slices"

	"github.com/linuxsong/ambi/core"
)

// TabOverflowMode controls how Tabs handles tabs that exceed the available
// main-axis space.
type TabOverflowMode uint8

const (
	// TabOverflowScroll scrolls overflowing tabs without an overflow menu button.
	TabOverflowScroll TabOverflowMode = iota
	// TabOverflowScrollMenu keeps tabs scrollable and shows an "All tabs" menu button when overflowing.
	TabOverflowScrollMenu
	// TabOverflowMenu collapses trailing non-pinned, unselected tabs into a "More tabs" menu via core.OverflowRow.
	TabOverflowMenu
)

// TabIndicatorPosition selects the edge where Tabs draws the active tab indicator.
type TabIndicatorPosition uint8

const (
	// TabIndicatorBottom places the indicator on the bottom edge (default for horizontal tabs).
	TabIndicatorBottom TabIndicatorPosition = iota
	// TabIndicatorTop places the indicator on the top edge.
	TabIndicatorTop
	// TabIndicatorStart places the indicator on the logical leading edge.
	TabIndicatorStart
	// TabIndicatorEnd places the indicator on the logical trailing edge (default for vertical tabs).
	TabIndicatorEnd
)

// TabIndicatorWidth controls whether the active indicator spans the whole tab
// or only its content area.
type TabIndicatorWidth uint8

const (
	// TabIndicatorFullWidth spans the entire tab width or height (default).
	TabIndicatorFullWidth TabIndicatorWidth = iota
	// TabIndicatorContentWidth spans only the icon and title/content wrapper.
	TabIndicatorContentWidth
)

type tabIndicatorOptions struct {
	color        core.Color
	hasColor     bool
	thickness    float32
	hasThickness bool
	radius       float32
	position     TabIndicatorPosition
	hasPosition  bool
	width        TabIndicatorWidth
	hidden       bool
}

// TabElement configures a single tab inside Tabs.
type TabElement struct {
	key      string
	title    string
	id       string
	icon     core.Element
	content  core.Element
	panel    core.Element
	tooltip  string
	disabled bool
	fixed    bool
	pinned   bool
}

type tabProps struct {
	key        string
	title      string
	id         string
	icon       core.Element
	hasIcon    bool
	content    core.Element
	hasContent bool
	panel      core.Element
	hasPanel   bool
	tooltip    string
	disabled   bool
	closable   bool
	pinned     bool
}

// Tab returns a tab builder identified by key with visible title.
func Tab(key, title string) *TabElement {
	return &TabElement{key: key, title: title}
}

// ID sets an explicit external node ID on the tab element.
func (t *TabElement) ID(id string) *TabElement {
	if t == nil {
		return nil
	}
	t.id = id
	return t
}

// Icon sets a leading icon element matching IconButton's core.Element slot contract.
func (t *TabElement) Icon(icon core.Element) *TabElement {
	if t == nil {
		return nil
	}
	t.icon = icon
	return t
}

// Content replaces the visible title text inside the tab while preserving title
// as the tab's accessible label.
func (t *TabElement) Content(content core.Element) *TabElement {
	if t == nil {
		return nil
	}
	t.content = content
	return t
}

// Panel attaches the panel content rendered when this tab is selected. If no
// tab in Tabs sets Panel, Tabs renders only the tab list bar so callers may
// render their own RoleTabPanel externally.
func (t *TabElement) Panel(content core.Element) *TabElement {
	if t == nil {
		return nil
	}
	t.panel = content
	return t
}

// Disabled prevents the user from selecting, closing, or reordering this tab.
func (t *TabElement) Disabled(disabled bool) *TabElement {
	if t == nil {
		return nil
	}
	t.disabled = disabled
	return t
}

// Closable controls whether this tab renders a close button and handles middle
// click / Delete when Tabs.OnClose is configured (defaults to true).
func (t *TabElement) Closable(closable bool) *TabElement {
	if t == nil {
		return nil
	}
	t.fixed = !closable
	return t
}

// Pinned keeps this tab visible under TabOverflowMenu and restricts keyboard
// reordering to the pinned zone.
func (t *TabElement) Pinned(pinned bool) *TabElement {
	if t == nil {
		return nil
	}
	t.pinned = pinned
	return t
}

// Tooltip stores optional tooltip metadata for this tab.
func (t *TabElement) Tooltip(text string) *TabElement {
	if t == nil {
		return nil
	}
	t.tooltip = text
	return t
}

func (t *TabElement) freeze() tabProps {
	icon, hasIcon := core.SingleSlot(t.icon)
	content, hasContent := core.SingleSlot(t.content)
	panel, hasPanel := core.SingleSlot(t.panel)
	return tabProps{
		key:        t.key,
		title:      t.title,
		id:         t.id,
		icon:       icon,
		hasIcon:    hasIcon,
		content:    content,
		hasContent: hasContent,
		panel:      panel,
		hasPanel:   hasPanel,
		tooltip:    t.tooltip,
		disabled:   t.disabled,
		closable:   !t.fixed,
		pinned:     t.pinned,
	}
}

// TabsElement configures a tab bar (and optional tab panel switcher) with
// roving keyboard focus, close buttons, overflow menus, and Alt+arrow reorder.
type TabsElement struct {
	common                  commonConfig
	tabs                    []tabProps
	selected                string
	bound                   *core.State[string]
	onSelect                func(*core.Cx, string)
	onClose                 func(*core.Cx, string)
	onReorder               func(*core.Cx, string, int)
	tabStyle                core.PartStyle
	closeStyle              core.PartStyle
	indicator               tabIndicatorOptions
	overflow                TabOverflowMode
	vertical                bool
	disableMiddleClickClose bool
	disabled                bool
	label                   string
	hasLabel                bool
}

type tabsProps struct {
	common                  commonConfig
	tabs                    []tabProps
	selected                string
	bound                   *core.State[string]
	onSelect                func(*core.Cx, string)
	onClose                 func(*core.Cx, string)
	onReorder               func(*core.Cx, string, int)
	tabStyle                core.PartStyle
	closeStyle              core.PartStyle
	indicator               tabIndicatorOptions
	overflow                TabOverflowMode
	vertical                bool
	disableMiddleClickClose bool
	disabled                bool
	label                   string
	hasLabel                bool
}

// Tabs returns a tab bar builder with selected highlighted.
func Tabs(selected string) *TabsElement {
	return &TabsElement{selected: selected}
}

// Tab appends a plain text tab identified by key.
func (e *TabsElement) Tab(key, title string) *TabsElement {
	if e == nil {
		return nil
	}
	e.tabs = append(e.tabs, tabProps{key: key, title: title, closable: true})
	return e
}

// Add appends tab descriptions in order, skipping nil entries.
func (e *TabsElement) Add(tabs ...*TabElement) *TabsElement {
	if e == nil {
		return nil
	}
	for _, tab := range tabs {
		if tab != nil {
			e.tabs = append(e.tabs, tab.freeze())
		}
	}
	return e
}

// Bind connects the selected tab key to a reactive State[string].
func (e *TabsElement) Bind(state *core.State[string]) *TabsElement {
	if e == nil {
		return nil
	}
	e.bound = state
	return e
}

// OnSelect sets the callback invoked when the user activates a different tab.
func (e *TabsElement) OnSelect(fn func(*core.Cx, string)) *TabsElement {
	if e == nil {
		return nil
	}
	e.onSelect = fn
	return e
}

// OnClose enables close buttons, middle-click closing, and Delete key closing.
func (e *TabsElement) OnClose(fn func(*core.Cx, string)) *TabsElement {
	if e == nil {
		return nil
	}
	e.onClose = fn
	return e
}

// OnReorder enables Alt+arrow keyboard reordering and announces the new slot.
// Pointer drag reordering will plug into this same callback once core drag
// primitives land (M1.4h-1) without changing public signatures.
func (e *TabsElement) OnReorder(fn func(*core.Cx, string, int)) *TabsElement {
	if e == nil {
		return nil
	}
	e.onReorder = fn
	return e
}

// MiddleClickClose controls whether middle-clicking a closable tab invokes
// OnClose (defaults to true).
func (e *TabsElement) MiddleClickClose(enabled bool) *TabsElement {
	if e == nil {
		return nil
	}
	e.disableMiddleClickClose = !enabled
	return e
}

// Vertical lays out tabs vertically with Up/Down navigation and a default
// TabIndicatorEnd selection bar.
func (e *TabsElement) Vertical() *TabsElement {
	if e == nil {
		return nil
	}
	e.vertical = true
	return e
}

// Overflow selects the tab overflow strategy.
func (e *TabsElement) Overflow(mode TabOverflowMode) *TabsElement {
	if e == nil {
		return nil
	}
	if mode > TabOverflowMenu {
		mode = TabOverflowScroll
	}
	e.overflow = mode
	return e
}

// Disabled disables the entire tab bar and removes all tabs from focus order.
func (e *TabsElement) Disabled(disabled bool) *TabsElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// Label sets the explicit accessible label for the RoleTabList container.
func (e *TabsElement) Label(label string) *TabsElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// TabStyle sets instance PartStyle overrides for tab shells.
func (e *TabsElement) TabStyle(style core.PartStyle) *TabsElement {
	if e == nil {
		return nil
	}
	e.tabStyle = style
	return e
}

// TabCloseStyle sets instance PartStyle overrides for tab close buttons.
func (e *TabsElement) TabCloseStyle(style core.PartStyle) *TabsElement {
	if e == nil {
		return nil
	}
	e.closeStyle = style
	return e
}

// IndicatorPosition sets the edge where the active tab indicator is drawn.
func (e *TabsElement) IndicatorPosition(position TabIndicatorPosition) *TabsElement {
	if e == nil {
		return nil
	}
	if position > TabIndicatorEnd {
		position = TabIndicatorBottom
	}
	e.indicator.position = position
	e.indicator.hasPosition = true
	return e
}

// IndicatorThickness sets the indicator thickness in logical pixels (default 2).
func (e *TabsElement) IndicatorThickness(thickness float32) *TabsElement {
	if e == nil {
		return nil
	}
	e.indicator.thickness = max(float32(0), sanitizeFinite(thickness))
	e.indicator.hasThickness = true
	return e
}

// IndicatorColor sets the selection indicator color (default core.ColorAccent).
func (e *TabsElement) IndicatorColor(color core.Color) *TabsElement {
	if e == nil {
		return nil
	}
	e.indicator.color = color
	e.indicator.hasColor = true
	return e
}

// IndicatorWidth controls whether the indicator spans the full tab or only its content.
func (e *TabsElement) IndicatorWidth(width TabIndicatorWidth) *TabsElement {
	if e == nil {
		return nil
	}
	if width > TabIndicatorContentWidth {
		width = TabIndicatorFullWidth
	}
	e.indicator.width = width
	return e
}

// IndicatorRadius sets the uniform corner radius of the indicator in logical pixels.
func (e *TabsElement) IndicatorRadius(radius float32) *TabsElement {
	if e == nil {
		return nil
	}
	e.indicator.radius = max(float32(0), sanitizeFinite(radius))
	return e
}

// IndicatorHidden hides or shows the active selection indicator.
func (e *TabsElement) IndicatorHidden(hidden bool) *TabsElement {
	if e == nil {
		return nil
	}
	e.indicator.hidden = hidden
	return e
}

// Style appends custom styles onto the tabs root container.
func (e *TabsElement) Style(styles ...core.Style) *TabsElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the tabs root container.
func (e *TabsElement) Paint(b core.PaintBindings) *TabsElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the tabs root node.
func (e *TabsElement) Ref(r *core.Ref) *TabsElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the tabs root as privacy-sensitive.
func (e *TabsElement) Private() *TabsElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the tabs root.
func (e *TabsElement) ID(id string) *TabsElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the tabs shell.
func (e *TabsElement) ScopeID(scope string) *TabsElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the tabs shell.
func (e *TabsElement) Key(key string) *TabsElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the tabs shell.
func (e *TabsElement) GlobalKey(key core.GlobalKey) *TabsElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

type tabsComp struct {
	props          core.ReadSource[tabsProps]
	scrollCtrl     *core.ScrollController
	overflowState  *core.OverflowState
	menuOpen       *core.State[bool]
	scrollOverflow *core.State[bool]
	triggerRef     *core.Ref
	tabRefs        map[string]*core.Ref
	middleDownKey  string
	lastRevealed   string
}

func newTabsComp(ic *core.InitContext, props core.ReadSource[tabsProps]) *tabsComp {
	c := &tabsComp{
		props:          props,
		scrollCtrl:     core.NewScrollController(),
		overflowState:  core.NewOverflowState(),
		menuOpen:       core.NewState(false),
		scrollOverflow: core.NewState(false),
		triggerRef:     core.NewRef(),
		tabRefs:        make(map[string]*core.Ref),
	}
	core.Effect(ic, func(cx *core.Cx) func() {
		p := c.props.Get(cx)
		c.pruneTabRefs(p.tabs)
		if p.overflow == TabOverflowScrollMenu {
			c.updateScrollOverflow(c.scrollCtrl.Info(), p.vertical)
		}
		if p.overflow == TabOverflowMenu && c.menuOpen.Peek() && !c.overflowState.HasOverflow(cx) {
			c.menuOpen.Set(false)
		}
		sel := readOrStateString(p.bound, cx, p.selected)
		if p.overflow == TabOverflowMenu || sel == "" || sel == c.lastRevealed {
			return nil
		}
		if ref := c.tabRefs[sel]; ref != nil {
			if id := ref.NodeID(); id.Valid() {
				c.lastRevealed = sel
				c.scrollCtrl.ScrollToNode(cx, id, core.ScrollOptions{})
			}
		}
		return nil
	})
	return c
}

func readOrStateString(bound *core.State[string], cx *core.Cx, fallback string) string {
	if bound == nil {
		return fallback
	}
	if cx != nil {
		return bound.Get(cx)
	}
	return bound.Peek()
}

func (c *tabsComp) tabRefFor(cx *core.Cx, key string) *core.Ref {
	if ref := c.tabRefs[key]; ref != nil {
		return ref
	}
	if core.IsVerifyReadOnly(cx) {
		return nil
	}
	ref := core.NewRef()
	c.tabRefs[key] = ref
	return ref
}

func (c *tabsComp) pruneTabRefs(tabs []tabProps) {
	if len(c.tabRefs) <= len(tabs) {
		return
	}
	keep := make(map[string]struct{}, len(tabs))
	for i := range tabs {
		keep[tabs[i].key] = struct{}{}
	}
	for k := range c.tabRefs {
		if _, ok := keep[k]; !ok {
			delete(c.tabRefs, k)
		}
	}
}

func tabIndexByKey(tabs []tabProps, key string) int {
	for i := range tabs {
		if tabs[i].key == key {
			return i
		}
	}
	return -1
}

func (c *tabsComp) selectTab(cx *core.Cx, key string) {
	p := c.props.Peek()
	if p.disabled {
		return
	}
	idx := tabIndexByKey(p.tabs, key)
	if idx < 0 || p.tabs[idx].disabled {
		return
	}
	cur := readOrStateString(p.bound, nil, p.selected)
	if key == cur {
		return
	}
	c.lastRevealed = ""
	if p.bound != nil {
		p.bound.Set(key)
	}
	if p.onSelect != nil {
		p.onSelect(cx, key)
	}
}

func (c *tabsComp) closeTab(cx *core.Cx, key string) {
	p := c.props.Peek()
	if p.disabled || p.onClose == nil {
		return
	}
	idx := tabIndexByKey(p.tabs, key)
	if idx < 0 || p.tabs[idx].disabled || !p.tabs[idx].closable {
		return
	}
	p.onClose(cx, key)
}

func (c *tabsComp) handleKeyDown(cx *core.Cx, ev core.KeyEvent) bool {
	p := c.props.Peek()
	if p.disabled {
		return false
	}
	selKey := readOrStateString(p.bound, nil, p.selected)
	sel := tabIndexByKey(p.tabs, selKey)
	if ev.Modifiers == core.ModifierAlt {
		return c.tryKeyReorder(cx, ev, &p, sel)
	}
	if ev.Modifiers != core.ModifierNone || ev.Key != core.KeyDelete || sel < 0 {
		return false
	}
	tab := p.tabs[sel]
	if p.onClose == nil || tab.disabled || !tab.closable {
		return false
	}
	p.onClose(cx, tab.key)
	return true
}

func (c *tabsComp) tryKeyReorder(cx *core.Cx, ev core.KeyEvent, p *tabsProps, sel int) bool {
	if p.onReorder == nil || sel < 0 || p.tabs[sel].disabled {
		return false
	}
	key := ev.Key
	if !p.vertical {
		key = logicalHorizontalKey(key, cx.LayoutDirection())
	}
	prevKey, nextKey := core.KeyLeft, core.KeyRight
	if p.vertical {
		prevKey, nextKey = core.KeyUp, core.KeyDown
	}
	var delta int
	switch key {
	case prevKey:
		delta = -1
	case nextKey:
		delta = 1
	default:
		return false
	}
	to := sel + delta
	if to < 0 || to >= len(p.tabs) || p.tabs[to].pinned != p.tabs[sel].pinned {
		return true
	}
	c.lastRevealed = ""
	moved := p.tabs[sel]
	p.onReorder(cx, moved.key, to)
	cx.Announce(readStrings(cx).movedItemAnnouncement(moved.title, to+1, len(p.tabs)), core.LivePolite)
	return true
}

func (c *tabsComp) updateScrollOverflow(info core.ScrollInfo, vertical bool) {
	can := info.CanScrollX()
	if vertical {
		can = info.CanScrollY()
	}
	if c.scrollOverflow.Peek() != can {
		c.scrollOverflow.Set(can)
	}
}

func (c *tabsComp) effectiveIndicator(p *tabsProps) tabIndicatorOptions {
	ind := p.indicator
	if p.vertical && !ind.hasPosition {
		ind.position = TabIndicatorEnd
	}
	return ind
}

func buildTabIndicator(ind tabIndicatorOptions, dir core.LayoutDirection) core.Element {
	thickness := float32(2)
	if ind.hasThickness {
		thickness = ind.thickness
	}
	if ind.hidden || thickness <= 0 {
		return nil
	}
	col := core.ColorAccent
	if ind.hasColor {
		col = ind.color
	}
	sb := core.NewStyle().Absolute().Background(col)
	if ind.radius > 0 {
		sb.Radius(ind.radius)
	}
	pos := ind.position
	rtl := dir == core.LayoutDirectionRightToLeft
	switch pos {
	case TabIndicatorTop:
		sb.Top(0).Left(0).Right(0).Height(thickness)
	case TabIndicatorStart:
		if rtl {
			sb.Top(0).Bottom(0).Right(0).Width(thickness)
		} else {
			sb.Top(0).Bottom(0).Left(0).Width(thickness)
		}
	case TabIndicatorEnd:
		if rtl {
			sb.Top(0).Bottom(0).Left(0).Width(thickness)
		} else {
			sb.Top(0).Bottom(0).Right(0).Width(thickness)
		}
	default:
		sb.Bottom(0).Left(0).Right(0).Height(thickness)
	}
	return core.WithSemantics(hiddenSem, core.IgnorePointer(core.Div().Style(sb.Build())))
}

func (c *tabsComp) buildTabElement(
	cx *core.Cx,
	th *core.Theme,
	m controlMetrics,
	p *tabsProps,
	tab tabProps,
	isSelected bool,
	ind tabIndicatorOptions,
) core.Element {
	tabDisabled := p.disabled || tab.disabled
	closable := p.onClose != nil && tab.closable

	sb := core.NewStyle().
		Row().AlignItems(core.Center).Gap(max(float32(4), m.gap-2)).
		PaddingStart(m.buttonPadX).Shrink(0).FocusRing(core.FocusRingAuto)
	if closable {
		sb.PaddingEnd(6)
	} else {
		sb.PaddingEnd(m.buttonPadX)
	}
	if p.vertical {
		sb.MinHeight(m.minHeight)
	} else {
		sb.MaxWidth(220)
	}
	if isSelected {
		sb.Background(core.ColorSurface).TextColor(core.ColorText)
	} else {
		sb.TextColor(core.ColorTextMuted)
	}
	if tabDisabled {
		sb.Cursor(core.CursorDefault)
	} else {
		sb.Cursor(core.CursorPointer)
	}
	if !isSelected && !tabDisabled {
		sb.HoverFunc(func(s *core.StyleBuilder) {
			s.Background(core.ColorSurfaceHover).TextColor(core.ColorText)
		})
	}
	if tab.disabled && !p.disabled {
		sb.DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5).Cursor(core.CursorDefault) })
	} else {
		sb.DisabledFunc(func(s *core.StyleBuilder) { s.Cursor(core.CursorDefault) })
	}

	var partFlags core.PartStyleFlags
	if isSelected {
		partFlags |= core.PartSelected
	}
	if tabDisabled {
		partFlags |= core.PartSkipHoverActive
	}
	if p.disabled {
		partFlags |= core.PartSkipDisabled
	}
	tabPart := core.PreparePartStyle(cx.ComponentStyles().Options().Tab, p.tabStyle, partFlags)

	var contentChildren []core.Element
	if tab.hasIcon {
		contentChildren = append(contentChildren, core.IgnorePointer(core.WithSemantics(hiddenSem, tab.icon)))
	}
	if tab.hasContent {
		contentChildren = append(contentChildren, core.IgnorePointer(tab.content))
	} else {
		txt := core.Text(tab.title).Style(btnTextTruncateStyle)
		contentChildren = append(contentChildren, txt)
	}

	var indicatorEl core.Element
	if isSelected {
		indicatorEl = buildTabIndicator(ind, cx.LayoutDirection())
	}

	bodyWrapSB := core.NewStyle().Row().AlignItems(core.Center).Gap(max(float32(4), m.gap-2)).Shrink(1).MinWidth(0)
	if p.vertical {
		bodyWrapSB.Grow(1)
	}
	var contentKids []core.Element
	contentKids = append(contentKids, contentChildren...)
	if indicatorEl != nil && ind.width == TabIndicatorContentWidth {
		contentKids = append(contentKids, indicatorEl)
	}
	bodyWrap := core.Div(contentKids...).Style(bodyWrapSB.Build())

	var tabChildren []core.Element
	tabChildren = append(tabChildren, bodyWrap)
	if closable {
		closeBtn := c.buildCloseButton(cx, th, p, tab, tabDisabled)
		tabChildren = append(tabChildren, closeBtn)
	}
	if indicatorEl != nil && ind.width == TabIndicatorFullWidth {
		tabChildren = append(tabChildren, indicatorEl)
	}

	d := core.Div(tabChildren...).
		Ref(c.tabRefFor(cx, tab.key)).
		Disabled(tabDisabled).
		Focusable(!tabDisabled).
		Style(sb.Build(), tabPart)
	if tab.id != "" {
		d.ID(tab.id)
	}
	key := tab.key
	if !tabDisabled {
		d.OnClick(func(ecx *core.Cx) { c.selectTab(ecx, key) })
		if closable && !p.disableMiddleClickClose {
			d.OnPointer(func(ecx *core.Cx, ev core.PointerEvent) bool {
				return c.handleTabMiddleClick(ecx, ev, key)
			})
		}
	}

	sem := core.NewSemantics().
		Role(core.RoleTab).
		Label(tab.title).
		Selected(isSelected)
	out := core.WithSemantics(sem.Build(), d)
	if isSelected {
		out = core.RovingActive(out)
	}
	return core.Keyed(tab.key, out)
}

func (c *tabsComp) handleTabMiddleClick(cx *core.Cx, ev core.PointerEvent, key string) bool {
	if ev.Button != core.PointerButtonMiddle {
		return false
	}
	if ev.Phase == core.PointerDown {
		c.middleDownKey = key
		return true
	}
	if ev.Phase == core.PointerUp && c.middleDownKey == key {
		c.middleDownKey = ""
		c.closeTab(cx, key)
		return true
	}
	return false
}

func (c *tabsComp) buildCloseButton(
	cx *core.Cx,
	th *core.Theme,
	p *tabsProps,
	tab tabProps,
	tabDisabled bool,
) core.Element {
	closeSB := core.NewStyle().
		Width(18).Height(18).Shrink(0).
		Radius(th.RadiusSmall).
		Row().AlignItems(core.Center).JustifyContent(core.Center).
		HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) })
	var closeFlags core.PartStyleFlags
	if tabDisabled {
		closeFlags |= core.PartSkipHoverActive
	}
	closePart := core.PreparePartStyle(cx.ComponentStyles().Options().TabClose, p.closeStyle, closeFlags)
	key := tab.key
	btn := core.Div(closeCrossCanvas(12)).
		Disabled(tabDisabled).
		Focusable(false).
		ExcludeFocus(true).
		Style(closeSB.Build(), closePart)
	if !tabDisabled {
		btn.OnClick(func(ecx *core.Cx) { c.closeTab(ecx, key) })
	}
	sem := core.NewSemantics().
		Role(core.RoleButton).
		Label(readStrings(cx).closeTab(tab.title))
	return core.WithSemantics(sem.Build(), btn)
}

func (c *tabsComp) buildOverflowButton(cx *core.Cx, m controlMetrics, p *tabsProps) core.Element {
	str := readStrings(cx)
	label := str.allTabs
	if p.overflow == TabOverflowMenu {
		label = str.moreTabs
	}
	btnSize := max(m.minHeight-2, 24)
	btnSB := core.NewStyle().
		Width(btnSize).Height(btnSize).Shrink(0).
		Radius(m.radius).
		Row().AlignItems(core.Center).JustifyContent(core.Center).
		TextColor(core.ColorText).
		HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
		DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5).Cursor(core.CursorDefault) })
	if p.disabled {
		btnSB.Cursor(core.CursorDefault)
	} else {
		btnSB.Cursor(core.CursorPointer)
	}
	btn := core.Div(chevronDownCanvas(14)).
		Ref(c.triggerRef).
		Disabled(p.disabled).
		Focusable(!p.disabled).
		Style(btnSB.Build())
	if !p.disabled {
		btn.OnClick(func(*core.Cx) {
			c.menuOpen.Set(!c.menuOpen.Peek())
		})
	}
	open := c.menuOpen.Get(cx) && !p.disabled
	sem := core.NewSemantics().
		Role(core.RoleButton).
		Label(label).
		HasPopup(core.PopupMenu).
		Expanded(open)
	return core.WithSemantics(sem.Build(), btn)
}

func (c *tabsComp) buildOverflowOverlay(cx *core.Cx, p *tabsProps, sel string) core.Element {
	if !c.menuOpen.Get(cx) || p.disabled || p.overflow == TabOverflowScroll {
		return nil
	}
	return core.Overlay(core.OverlaySpec{
		AnchorRef:             c.triggerRef,
		TriggerRef:            c.triggerRef,
		Placement:             core.OverlayBelow,
		Gap:                   4,
		DismissOnOutsideClick: true,
		DismissOnEscape:       true,
		DismissOnHidden:       true,
		FocusOnOpen:           true,
		RestoreFocus:          true,
		OnDismiss: func(*core.Cx) {
			c.menuOpen.Set(false)
		},
		Content: func(ocx *core.Cx) core.Element {
			return c.buildOverflowMenuContent(ocx, sel)
		},
	})
}

func (c *tabsComp) buildOverflowMenuContent(cx *core.Cx, sel string) core.Element {
	p := c.props.Get(cx)
	th := cx.Theme()
	m := resolveControlMetrics(th, cx.ControlSize(), cx.TextScale())
	var indices []int
	if p.overflow == TabOverflowMenu {
		indices = c.overflowState.Collapsed(cx)
	} else {
		indices = make([]int, len(p.tabs))
		for i := range p.tabs {
			indices[i] = i
		}
	}
	items := make([]core.Element, 0, len(indices))
	for _, idx := range indices {
		if idx < 0 || idx >= len(p.tabs) {
			continue
		}
		tab := p.tabs[idx]
		items = append(items, c.buildOverflowMenuItem(m, p.overflow, tab, tab.key == sel))
	}
	cardSB := core.NewStyle().
		Column().MinWidth(160).Padding(4).Gap(2).
		Radius(th.Radius).
		Border(1, core.ColorBorder).
		Background(core.ColorSurface).
		Elevation(core.ElevationFloating)
	card := core.Div(items...).Style(cardSB.Build())
	sem := core.NewSemantics().Role(core.RoleMenu).Label(readStrings(cx).allTabs)
	return core.WithSemantics(sem.Build(), card)
}

func (c *tabsComp) buildOverflowMenuItem(
	m controlMetrics,
	mode TabOverflowMode,
	tab tabProps,
	isSelected bool,
) core.Element {
	sb := core.NewStyle().
		Row().AlignItems(core.Center).Gap(m.gap).
		MinHeight(max(m.minHeight-4, 24)).PaddingX(8).Radius(4).
		TextColor(core.ColorText).FontSize(m.fontSize).
		DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5).Cursor(core.CursorDefault) })
	if tab.disabled {
		sb.Cursor(core.CursorDefault)
	} else {
		sb.Cursor(core.CursorPointer).HoverFunc(func(s *core.StyleBuilder) {
			s.Background(core.ColorSurfaceHover)
		})
	}
	var body []core.Element
	if mode == TabOverflowScrollMenu {
		mark := core.Div().Style(core.NewStyle().Width(14).Height(14).Shrink(0).Build())
		if isSelected {
			mark = core.Div(checkmarkCanvas(14)).Style(core.NewStyle().Width(14).Height(14).Shrink(0).Build())
		}
		body = append(body, core.IgnorePointer(mark))
	}
	body = append(body, core.Text(tab.title).Style(btnTextTruncateStyle))
	key := tab.key
	item := core.Div(body...).Disabled(tab.disabled).Focusable(!tab.disabled).Style(sb.Build())
	if !tab.disabled {
		item.OnClick(func(ecx *core.Cx) {
			c.menuOpen.Set(false)
			c.selectTab(ecx, key)
		})
	}
	role := core.RoleMenuItem
	sem := core.NewSemantics().Role(role).Label(tab.title)
	if mode == TabOverflowScrollMenu {
		role = core.RoleMenuItemCheckbox
		tri := core.TriStateFalse
		if isSelected {
			tri = core.TriStateTrue
		}
		sem = core.NewSemantics().Role(role).Label(tab.title).Checked(tri)
	}
	return core.Keyed(tab.key, core.WithSemantics(sem.Build(), item))
}

func (c *tabsComp) buildTabBar(
	cx *core.Cx,
	th *core.Theme,
	m controlMetrics,
	p *tabsProps,
	sel string,
) core.Element {
	ind := c.effectiveIndicator(p)
	orient := core.RovingHorizontal
	semOrient := core.OrientationHorizontal
	if p.vertical {
		orient = core.RovingVertical
		semOrient = core.OrientationVertical
	}
	listSem := core.NewSemantics().Role(core.RoleTabList).Orientation(semOrient)
	if p.hasLabel {
		listSem.Label(p.label)
	}
	rovingOpts := core.RovingOptions{
		Orientation:    orient,
		Boundary:       core.RovingWrap,
		HomeEnd:        core.RovingHomeEndEnabled,
		ActivateOnMove: true,
	}

	if p.overflow == TabOverflowMenu {
		return c.buildOverflowRowBar(cx, th, m, p, sel, ind, listSem.Build(), rovingOpts)
	}
	return c.buildScrollBar(cx, th, m, p, sel, ind, listSem.Build(), rovingOpts)
}

func (c *tabsComp) buildOverflowRowBar(
	cx *core.Cx,
	_ *core.Theme,
	m controlMetrics,
	p *tabsProps,
	sel string,
	ind tabIndicatorOptions,
	listSem core.Semantics,
	rovingOpts core.RovingOptions,
) core.Element {
	items := make([]core.OverflowItemSpec, len(p.tabs))
	for i := range p.tabs {
		tab := p.tabs[i]
		el := c.buildTabElement(cx, cx.Theme(), m, p, tab, tab.key == sel, ind)
		items[i] = core.OverflowItemSpec{
			Kind:   core.OverflowItemNormal,
			Pinned: tab.pinned || tab.key == sel,
			Child:  el,
		}
	}
	rowSB := core.NewStyle().Gap(2).Grow(1).Shrink(1).TextColor(core.ColorTextMuted).FontSize(m.fontSize).
		DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5) })
	if p.vertical {
		rowSB.Column().AlignItems(core.Stretch).MinHeight(0)
	} else {
		rowSB.Row().AlignItems(core.Stretch).MinWidth(0).MinHeight(m.minHeight + 2)
	}
	trigger := c.buildOverflowButton(cx, m, p)
	row := core.OverflowRow(core.OverflowRowSpec{
		Items:           items,
		OverflowTrigger: trigger,
		State:           c.overflowState,
	}).Disabled(p.disabled).Style(rowSB.Build())

	bar := core.RovingGroup(rovingOpts, core.OnKeyDown(c.handleKeyDown, core.WithSemantics(listSem, row)))
	ov := c.buildOverflowOverlay(cx, p, sel)
	if ov == nil {
		return bar
	}
	wrapSB := core.NewStyle().Grow(1).Shrink(1)
	if p.vertical {
		wrapSB.Column().AlignItems(core.Stretch).MinHeight(0)
	} else {
		wrapSB.Row().AlignItems(core.Stretch).MinWidth(0)
	}
	return core.Div(bar, ov).Style(wrapSB.Build())
}

func (c *tabsComp) buildScrollBar(
	cx *core.Cx,
	th *core.Theme,
	m controlMetrics,
	p *tabsProps,
	sel string,
	ind tabIndicatorOptions,
	listSem core.Semantics,
	rovingOpts core.RovingOptions,
) core.Element {
	children := make([]core.Element, len(p.tabs))
	for i := range p.tabs {
		tab := p.tabs[i]
		children[i] = c.buildTabElement(cx, th, m, p, tab, tab.key == sel, ind)
	}
	listSB := core.NewStyle().Gap(2).Shrink(0).TextColor(core.ColorTextMuted).FontSize(m.fontSize)
	axis := core.ScrollAxisHorizontal
	if p.vertical {
		listSB.Column().AlignItems(core.Stretch)
		axis = core.ScrollAxisVertical
	} else {
		listSB.Row().AlignItems(core.Stretch).MinHeight(m.minHeight + 2)
	}
	listDiv := core.Div(children...).Disabled(p.disabled).Style(listSB.Build())
	listEl := core.RovingGroup(rovingOpts, core.OnKeyDown(c.handleKeyDown, core.WithSemantics(listSem, listDiv)))

	scrollSB := core.NewStyle().Grow(1).Shrink(1)
	if p.vertical {
		scrollSB.MinHeight(0)
	} else {
		scrollSB.MinWidth(0)
	}
	vertical := p.vertical
	sv := core.ScrollView(core.ScrollViewSpec{
		Axis:       axis,
		Controller: c.scrollCtrl,
		ScrollbarX: core.ScrollbarVisibilityHidden,
		ScrollbarY: core.ScrollbarVisibilityHidden,
		OnScroll: func(_ *core.Cx, info core.ScrollInfo) {
			c.updateScrollOverflow(info, vertical)
		},
		Child: listEl,
	}).Disabled(p.disabled).Style(scrollSB.Build())

	if p.overflow != TabOverflowScrollMenu {
		return sv
	}
	showBtn := c.scrollOverflow.Get(cx)
	var btn core.Element
	if showBtn {
		btn = c.buildOverflowButton(cx, m, p)
	}
	ov := c.buildOverflowOverlay(cx, p, sel)
	wrapSB := core.NewStyle().Grow(1).Shrink(1).AlignItems(core.Center).Gap(2)
	if p.vertical {
		wrapSB.Column().AlignItems(core.Stretch).MinHeight(0)
	} else {
		wrapSB.Row().MinWidth(0).MinHeight(m.minHeight + 2)
	}
	wrap := core.Div(sv, btn, ov).Disabled(p.disabled).Style(wrapSB.Build()).
		OnSizeChange(func(*core.Cx, core.Size) {
			c.updateScrollOverflow(c.scrollCtrl.Info(), vertical)
		})
	return wrap
}

func (c *tabsComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	th := cx.Theme()
	m := resolveControlMetrics(th, cx.ControlSize(), cx.TextScale())
	sel := readOrStateString(p.bound, cx, p.selected)

	hasAnyPanel := false
	selIdx := -1
	for i := range p.tabs {
		tab := &p.tabs[i]
		if tab.hasPanel {
			hasAnyPanel = true
		}
		if tab.key == sel {
			selIdx = i
		}
	}

	bar := c.buildTabBar(cx, th, m, &p, sel)
	if !hasAnyPanel {
		rootSB := core.NewStyle().Shrink(0).DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5) })
		if p.vertical {
			rootSB.Column().AlignItems(core.Stretch)
		} else {
			rootSB.Row().AlignItems(core.Stretch)
		}
		root := core.Div(bar).Disabled(p.disabled)
		return applyRootVisual(root, rootSB.Build(), p.common)
	}

	var panelBody core.Element
	panelSem := core.NewSemantics().Role(core.RoleTabPanel)
	if selIdx >= 0 {
		selTab := p.tabs[selIdx]
		if selTab.hasPanel {
			panelBody = selTab.panel
		}
		panelSem.Label(selTab.title).LabelledBy(c.tabRefFor(cx, selTab.key))
	}
	panelEl := core.WithSemantics(panelSem.Build(), core.Div(panelBody).Style(
		core.NewStyle().Grow(1).Shrink(1).MinWidth(0).MinHeight(0).Build(),
	))

	rootSB := core.NewStyle().AlignItems(core.Stretch).DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5) })
	if p.vertical {
		rootSB.Row()
	} else {
		rootSB.Column()
	}
	root := core.Div(bar, panelEl).Disabled(p.disabled)
	return applyRootVisual(root, rootSB.Build(), p.common)
}

// Element freezes the Tabs builder into an immutable core.Element.
func (e *TabsElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := tabsProps{
		common:                  e.common.freeze(),
		tabs:                    slices.Clone(e.tabs),
		selected:                e.selected,
		bound:                   e.bound,
		onSelect:                e.onSelect,
		onClose:                 e.onClose,
		onReorder:               e.onReorder,
		tabStyle:                e.tabStyle,
		closeStyle:              e.closeStyle,
		indicator:               e.indicator,
		overflow:                e.overflow,
		vertical:                e.vertical,
		disableMiddleClickClose: e.disableMiddleClickClose,
		disabled:                e.disabled,
		label:                   e.label,
		hasLabel:                e.hasLabel,
	}
	el := core.MountWith(p, newTabsComp)
	return applyShellIdentity(el, p.common.ident)
}
