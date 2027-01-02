package widgets

import (
	"runtime"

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
	disabled bool
	fixed    bool
	pinned   bool
}

type tabProps struct {
	key        string
	refKey     string
	title      string
	id         string
	icon       core.Element
	hasIcon    bool
	content    core.Element
	hasContent bool
	panel      core.Element
	hasPanel   bool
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
		disabled:   t.disabled,
		closable:   !t.fixed,
		pinned:     t.pinned,
	}
}

// TabsElement configures a controlled tab bar (and optional tab panel switcher)
// with roving keyboard focus, close buttons, overflow menus, and Alt+arrow reorder.
type TabsElement struct {
	common                  commonConfig
	tabs                    []tabProps
	selected                string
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

// Tabs returns a controlled tab bar builder with selected highlighted. Handle
// OnSelect to store selection updates. Callers should supply unique tab keys;
// duplicate keys do not panic, but controlled callbacks match by raw key.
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
// Pointer drag reordering plugs into this same callback signature once core
// drag primitives are available.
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

type tabsMenuState struct {
	open bool
	mode TabOverflowMode
}

type tabsRevealKey struct {
	selected       string
	selectedIndex  int
	precedingHash  uint64
	tabLayoutRev   uint64
	direction      core.LayoutDirection
	scrollNode     core.NodeID
	overflow       TabOverflowMode
	vertical       bool
	scrollOverflow bool
	viewportMain   float32
	contentMain    float32
}

type tabMiddleDown struct {
	active      bool
	refKey      string
	pointerID   core.PointerID
	pointerType core.PointerType
}

type tabsComp struct {
	props          core.ReadSource[tabsProps]
	scrollCtrl     *core.ScrollController
	overflowState  *core.OverflowState
	menuState      *core.State[tabsMenuState]
	scrollOverflow *core.State[bool]
	scrollViewport *core.State[core.Size]
	scrollContent  *core.State[core.Size]
	tabLayoutRev   *core.State[uint64]
	triggerRef     *core.Ref
	tabRefs        map[string]*core.Ref
	tabSizes       map[string]core.Size
	middleDown     tabMiddleDown
	lastReveal     tabsRevealKey
	lastWrapSize   core.Size
	hasWrapSize    bool
}

func newTabsComp(ic *core.InitContext, props core.ReadSource[tabsProps]) *tabsComp {
	c := &tabsComp{
		props:          props,
		scrollCtrl:     core.NewScrollController(),
		overflowState:  core.NewOverflowState(),
		menuState:      core.NewState(tabsMenuState{}),
		scrollOverflow: core.NewState(false),
		scrollViewport: core.NewState(core.Size{}),
		scrollContent:  core.NewState(core.Size{}),
		tabLayoutRev:   core.NewState(uint64(0)),
		triggerRef:     core.NewRef(),
		tabRefs:        make(map[string]*core.Ref),
		tabSizes:       make(map[string]core.Size),
	}
	core.Effect(ic, func(cx *core.Cx) func() {
		dir := cx.LayoutDirection()
		layoutRev := c.tabLayoutRev.Get(cx)
		p := c.props.Get(cx)
		viewport := c.scrollViewport.Get(cx)
		content := c.scrollContent.Get(cx)
		c.pruneTabRefs(p.tabs)
		if c.middleDown.active {
			idx := tabIndexByRefKey(p.tabs, c.middleDown.refKey)
			validMiddle := idx >= 0 && !p.disabled && !p.disableMiddleClickClose &&
				p.onClose != nil && !p.tabs[idx].disabled && p.tabs[idx].closable
			if !validMiddle {
				c.middleDown = tabMiddleDown{}
			}
		}
		if p.overflow != TabOverflowScrollMenu {
			c.hasWrapSize = false
		} else {
			c.updateScrollOverflow(c.scrollCtrl.Info(), p.vertical, p.overflow)
		}
		if st := c.menuState.Get(cx); st.open && (st.mode != p.overflow || !c.tabsOverflowReady(cx, &p)) {
			c.setMenuOpen(false, 0)
		}
		if p.overflow == TabOverflowMenu {
			c.lastReveal = tabsRevealKey{}
			return nil
		}
		idx := tabIndexByKey(p.tabs, p.selected)
		if idx < 0 {
			c.lastReveal = tabsRevealKey{}
			return nil
		}
		vpMain := viewport.Width
		contentMain := content.Width
		if p.vertical {
			vpMain = viewport.Height
			contentMain = content.Height
		}
		key := tabsRevealKey{
			selected:       p.selected,
			selectedIndex:  idx,
			precedingHash:  tabsPrecedingHash(p.tabs, idx),
			tabLayoutRev:   layoutRev,
			direction:      dir,
			scrollNode:     c.scrollCtrl.NodeID(),
			overflow:       p.overflow,
			vertical:       p.vertical,
			scrollOverflow: c.scrollOverflow.Get(cx),
			viewportMain:   vpMain,
			contentMain:    contentMain,
		}
		if key == c.lastReveal {
			return nil
		}
		c.revealTabByRefKey(cx, key, p.tabs[idx].refKey)
		return nil
	})
	return c
}

func (c *tabsComp) OnUnmount() {
	c.middleDown = tabMiddleDown{}
}

func (c *tabsComp) isMenuOpen(rc core.ReadContext, p *tabsProps) bool {
	st := c.menuState.Get(rc)
	return st.open && st.mode == p.overflow && c.tabsOverflowReady(rc, p)
}

func (c *tabsComp) peekMenuOpenFor(p *tabsProps) bool {
	st := c.menuState.Peek()
	return st.open && st.mode == p.overflow
}

func (c *tabsComp) setMenuOpen(open bool, mode TabOverflowMode) {
	next := tabsMenuState{open: open, mode: mode}
	if !open {
		next.mode = 0
	}
	if c.menuState.Peek() != next {
		c.menuState.Set(next)
	}
}

func (c *tabsComp) tabsOverflowReady(rc core.ReadContext, p *tabsProps) bool {
	if p.disabled {
		return false
	}
	switch p.overflow {
	case TabOverflowMenu:
		return c.overflowState.HasOverflow(rc)
	case TabOverflowScrollMenu:
		return c.scrollOverflow.Get(rc)
	default:
		return false
	}
}

func (c *tabsComp) revealTabByRefKey(cx *core.Cx, key tabsRevealKey, refKey string) {
	ref := c.tabRefs[refKey]
	if ref == nil {
		return
	}
	id := ref.NodeID()
	if !id.Valid() {
		return
	}
	c.lastReveal = key
	c.scrollCtrl.ScrollToNode(cx, id, core.ScrollOptions{
		OnSettled: func(_ *core.Cx, completed bool) {
			if !completed && c.lastReveal == key {
				c.lastReveal = tabsRevealKey{}
			}
		},
	})
}

func (c *tabsComp) tabRefFor(cx *core.Cx, refKey string) *core.Ref {
	if ref := c.tabRefs[refKey]; ref != nil {
		return ref
	}
	if core.IsVerifyReadOnly(cx) {
		return nil
	}
	ref := core.NewRef()
	c.tabRefs[refKey] = ref
	return ref
}

func (c *tabsComp) pruneTabRefs(tabs []tabProps) {
	if len(c.tabRefs) == 0 && len(c.tabSizes) == 0 {
		return
	}
	keep := make(map[string]struct{}, len(tabs))
	for i := range tabs {
		keep[tabs[i].refKey] = struct{}{}
	}
	for k := range c.tabRefs {
		if _, ok := keep[k]; !ok {
			delete(c.tabRefs, k)
		}
	}
	for k := range c.tabSizes {
		if _, ok := keep[k]; !ok {
			delete(c.tabSizes, k)
		}
	}
}

func tabsPrecedingHash(tabs []tabProps, idx int) uint64 {
	const offset64 = uint64(14695981039346656037)
	const prime64 = uint64(1099511628211)
	hash := offset64
	for i := range idx {
		key := tabs[i].refKey
		for j := range len(key) {
			hash ^= uint64(key[j])
			hash *= prime64
		}
		for shift := uint(0); shift < 64; shift += 8 {
			hash ^= uint64(byte(uint64(len(key)) >> shift))
			hash *= prime64
		}
	}
	return hash
}

func tabIndexByKey(tabs []tabProps, key string) int {
	for i := range tabs {
		if tabs[i].key == key {
			return i
		}
	}
	return -1
}

func tabIndexByRefKey(tabs []tabProps, refKey string) int {
	for i := range tabs {
		if tabs[i].refKey == refKey {
			return i
		}
	}
	return -1
}

func (c *tabsComp) targetTabIndex(cx *core.Cx, p *tabsProps) int {
	focused := cx.FocusedNode()
	if focused.Valid() {
		for i := range p.tabs {
			if ref := c.tabRefs[p.tabs[i].refKey]; ref != nil && ref.NodeID() == focused {
				return i
			}
		}
		return -1
	}
	return tabIndexByKey(p.tabs, p.selected)
}

func (c *tabsComp) selectTab(cx *core.Cx, refKey string, revealCurrent bool) {
	p := c.props.Peek()
	if p.disabled {
		return
	}
	idx := tabIndexByRefKey(p.tabs, refKey)
	if idx < 0 || p.tabs[idx].disabled {
		return
	}
	key := p.tabs[idx].key
	if key == p.selected {
		if revealCurrent && p.overflow != TabOverflowMenu {
			c.lastReveal = tabsRevealKey{}
			info := c.scrollCtrl.Info()
			vpMain := info.Viewport.Width
			contentMain := info.ContentSize.Width
			if p.vertical {
				vpMain = info.Viewport.Height
				contentMain = info.ContentSize.Height
			}
			revealKey := tabsRevealKey{
				selected:       key,
				selectedIndex:  idx,
				precedingHash:  tabsPrecedingHash(p.tabs, idx),
				tabLayoutRev:   c.tabLayoutRev.Peek(),
				direction:      cx.LayoutDirection(),
				scrollNode:     c.scrollCtrl.NodeID(),
				overflow:       p.overflow,
				vertical:       p.vertical,
				scrollOverflow: c.scrollOverflow.Peek(),
				viewportMain:   vpMain,
				contentMain:    contentMain,
			}
			c.revealTabByRefKey(cx, revealKey, refKey)
		}
		return
	}
	c.lastReveal = tabsRevealKey{}
	if p.onSelect != nil {
		p.onSelect(cx, key)
	}
}

func (c *tabsComp) closeTabByIndex(cx *core.Cx, p *tabsProps, idx int) bool {
	if p.disabled || p.onClose == nil || idx < 0 || idx >= len(p.tabs) {
		return false
	}
	tab := &p.tabs[idx]
	if tab.disabled || !tab.closable {
		return false
	}
	p.onClose(cx, tab.key)
	return true
}

func (c *tabsComp) handleKeyDown(cx *core.Cx, ev core.KeyEvent) bool {
	p := c.props.Peek()
	if p.disabled {
		return false
	}
	idx := c.targetTabIndex(cx, &p)
	if ev.Modifiers == core.ModifierAlt {
		return c.tryKeyReorder(cx, ev, &p, idx)
	}
	if !isTabCloseKeyForOS(ev, runtime.GOOS) {
		return false
	}
	if ev.Repeat {
		return idx >= 0 && p.onClose != nil && !p.tabs[idx].disabled && p.tabs[idx].closable
	}
	return c.closeTabByIndex(cx, &p, idx)
}

func isTabCloseKeyForOS(ev core.KeyEvent, goos string) bool {
	return ev.Modifiers == core.ModifierNone &&
		(ev.Key == core.KeyDelete || (goos == "darwin" && ev.Key == core.KeyBackspace))
}

func (c *tabsComp) tryKeyReorder(cx *core.Cx, ev core.KeyEvent, p *tabsProps, idx int) bool {
	if p.onReorder == nil || idx < 0 || p.tabs[idx].disabled {
		return false
	}
	key := ev.Key
	if !p.vertical {
		key = logicalHorizontalKey(cx.LayoutDirection(), key)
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
	if ev.Repeat {
		return true
	}
	to := idx + delta
	if to < 0 || to >= len(p.tabs) || p.tabs[to].pinned != p.tabs[idx].pinned || p.tabs[to].disabled {
		return true
	}
	c.lastReveal = tabsRevealKey{}
	moved := &p.tabs[idx]
	p.onReorder(cx, moved.key, to)
	cx.Announce(readStrings(cx).movedItemAnnouncement(moved.title, to+1, len(p.tabs)), core.LivePolite)
	return true
}

func (c *tabsComp) updateScrollOverflow(info core.ScrollInfo, vertical bool, mode TabOverflowMode) {
	if c.scrollViewport.Peek() != info.Viewport {
		c.scrollViewport.Set(info.Viewport)
	}
	if c.scrollContent.Peek() != info.ContentSize {
		c.scrollContent.Set(info.ContentSize)
	}
	// Compare content size against the outer wrapper span (not the viewport
	// shrunk by the overflow button) so showing the button never oscillates.
	contentMain := info.ContentSize.Width
	viewMain := info.Viewport.Width
	if vertical {
		contentMain = info.ContentSize.Height
		viewMain = info.Viewport.Height
	}
	avail := viewMain
	if c.hasWrapSize {
		wrapMain := c.lastWrapSize.Width
		if vertical {
			wrapMain = c.lastWrapSize.Height
		}
		if wrapMain > 0 {
			avail = wrapMain
		}
	}
	can := contentMain > avail+0.5
	if c.scrollOverflow.Peek() != can {
		c.scrollOverflow.Set(can)
	}
	if !can && mode == TabOverflowScrollMenu && c.menuState.Peek().open && c.menuState.Peek().mode == TabOverflowScrollMenu {
		c.setMenuOpen(false, 0)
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
	rtl := dir == core.LayoutDirectionRightToLeft
	switch ind.position {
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
	tab *tabProps,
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
		partFlags |= core.PartSelected | core.PartNoSelectedBaseHover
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
		contentChildren = append(contentChildren, buildDecorativeIcon(tab.icon))
	}
	if tab.hasContent {
		contentWrap := core.Div(tab.content).ExcludeFocus(true).Style(
			core.NewStyle().Row().AlignItems(core.Center).Shrink(1).MinWidth(0).Build(),
		)
		contentChildren = append(contentChildren, core.IgnorePointer(core.WithSemantics(hiddenSem, contentWrap)))
	} else {
		contentChildren = append(contentChildren, core.Text(tab.title).Style(btnTextTruncateStyle))
	}

	var indicatorEl core.Element
	if isSelected {
		indicatorEl = buildTabIndicator(ind, cx.LayoutDirection())
	}

	bodyWrapSB := core.NewStyle().Row().AlignItems(core.Center).Gap(max(float32(4), m.gap-2)).Shrink(1).MinWidth(0)
	if p.vertical {
		bodyWrapSB.Grow(1)
	}
	contentKids := contentChildren
	if indicatorEl != nil && ind.width == TabIndicatorContentWidth {
		contentKids = append(contentKids, indicatorEl)
	}
	bodyWrap := core.Div(contentKids...).Style(bodyWrapSB.Build())

	tabChildren := []core.Element{bodyWrap}
	if closable {
		tabChildren = append(tabChildren, c.buildCloseButton(cx, th, p, tab, tabDisabled, isSelected))
	}
	if indicatorEl != nil && ind.width == TabIndicatorFullWidth {
		tabChildren = append(tabChildren, indicatorEl)
	}

	refKey := tab.refKey
	d := core.Div(tabChildren...).
		Ref(c.tabRefFor(cx, tab.refKey)).
		Disabled(tabDisabled).
		Focusable(!tabDisabled).
		Style(sb.Build(), tabPart).
		OnSizeChange(func(_ *core.Cx, sz core.Size) {
			prev, ok := c.tabSizes[refKey]
			if !ok {
				c.tabSizes[refKey] = sz
				return
			}
			if prev != sz {
				c.tabSizes[refKey] = sz
				c.tabLayoutRev.Set(c.tabLayoutRev.Peek() + 1)
			}
		})
	if tab.id != "" {
		d.ID(tab.id)
	}
	if !tabDisabled {
		d.OnClick(func(ecx *core.Cx) { c.selectTab(ecx, refKey, false) })
		if closable && !p.disableMiddleClickClose {
			d.OnPointer(func(ecx *core.Cx, ev core.PointerEvent) bool {
				return c.handleTabMiddleClick(ecx, ev, refKey)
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
	return core.Keyed(refKey, out)
}

func (c *tabsComp) handleTabMiddleClick(cx *core.Cx, ev core.PointerEvent, refKey string) bool {
	matches := c.middleDown.active && c.middleDown.refKey == refKey &&
		c.middleDown.pointerID == ev.PointerID && c.middleDown.pointerType == ev.Type
	if (ev.Phase == core.PointerCancel || ev.Phase == core.PointerLeave) && matches {
		c.middleDown = tabMiddleDown{}
		return ev.Phase == core.PointerCancel
	}
	if ev.Button != core.PointerButtonMiddle {
		return false
	}
	if ev.Phase == core.PointerDown {
		c.middleDown = tabMiddleDown{
			active:      true,
			refKey:      refKey,
			pointerID:   ev.PointerID,
			pointerType: ev.Type,
		}
		return true
	}
	if ev.Phase == core.PointerUp && matches {
		c.middleDown = tabMiddleDown{}
		p := c.props.Peek()
		c.closeTabByIndex(cx, &p, tabIndexByRefKey(p.tabs, refKey))
		return true
	}
	return false
}

func (c *tabsComp) buildCloseButton(
	cx *core.Cx,
	th *core.Theme,
	p *tabsProps,
	tab *tabProps,
	tabDisabled bool,
	isSelected bool,
) core.Element {
	closeSB := core.NewStyle().
		Width(18).Height(18).Shrink(0).
		Radius(th.RadiusSmall).
		Row().AlignItems(core.Center).JustifyContent(core.Center).
		HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
		DisabledFunc(func(s *core.StyleBuilder) { s.Cursor(core.CursorDefault) })
	if tabDisabled {
		closeSB.Cursor(core.CursorDefault)
	} else {
		closeSB.Cursor(core.CursorPointer)
	}
	var closeFlags core.PartStyleFlags
	if isSelected {
		closeFlags |= core.PartSelected
	}
	if tabDisabled {
		closeFlags |= core.PartSkipHoverActive | core.PartSkipDisabled
	}
	closePart := core.PreparePartStyle(cx.ComponentStyles().Options().TabClose, p.closeStyle, closeFlags)
	refKey := tab.refKey
	btn := core.Div(closeCrossCanvas(12)).
		Disabled(tabDisabled).
		Focusable(false).
		ExcludeFocus(true).
		Style(closeSB.Build(), closePart)
	if tab.id != "" {
		btn.ID("close")
	}
	if !tabDisabled {
		btn.OnClick(func(ecx *core.Cx) {
			curP := c.props.Peek()
			c.closeTabByIndex(ecx, &curP, tabIndexByRefKey(curP.tabs, refKey))
		})
	}
	sem := core.NewSemantics().
		Role(core.RoleButton).
		Label(readStrings(cx).closeTab(tab.title))
	out := core.WithSemantics(sem.Build(), btn)
	if tab.id != "" {
		out = core.WithScopeID(tab.id, out)
	}
	return out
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
		DisabledFunc(func(s *core.StyleBuilder) { s.Cursor(core.CursorDefault) })
	if p.disabled {
		btnSB.Cursor(core.CursorDefault)
	} else {
		btnSB.Cursor(core.CursorPointer)
	}
	btn := core.Div(tabsChevronDownCanvas(14)).
		Ref(c.triggerRef).
		Disabled(p.disabled).
		Focusable(!p.disabled).
		Style(btnSB.Build())
	if !p.disabled {
		mode := p.overflow
		btn.OnClick(func(*core.Cx) {
			c.setMenuOpen(!c.peekMenuOpenFor(p), mode)
		})
	}
	open := c.isMenuOpen(cx, p)
	sem := core.NewSemantics().
		Role(core.RoleButton).
		Label(label).
		HasPopup(core.PopupMenu).
		Expanded(open)
	return core.WithSemantics(sem.Build(), btn)
}

type tabsOverflowMenuProps struct {
	tabs      []tabProps
	selIdx    int
	mode      TabOverflowMode
	indices   []int
	menuLabel string
	onPick    func(*core.Cx, string)
}

type tabsOverflowMenuComp struct {
	props              core.ReadSource[tabsOverflowMenuProps]
	scrollCtrl         *core.ScrollController
	selectedRef        *core.Ref
	lastRevealedRefKey string
	hasRevealed        bool
}

func newTabsOverflowMenuComp(ic *core.InitContext, props core.ReadSource[tabsOverflowMenuProps]) *tabsOverflowMenuComp {
	m := &tabsOverflowMenuComp{
		props:       props,
		scrollCtrl:  core.NewScrollController(),
		selectedRef: core.NewRef(),
	}
	core.Effect(ic, func(cx *core.Cx) func() {
		p := m.props.Get(cx)
		if p.mode != TabOverflowScrollMenu || p.selIdx < 0 || p.selIdx >= len(p.tabs) {
			m.hasRevealed = false
			m.lastRevealedRefKey = ""
			return nil
		}
		refKey := p.tabs[p.selIdx].refKey
		if m.hasRevealed && m.lastRevealedRefKey == refKey {
			return nil
		}
		id := m.selectedRef.NodeID()
		if id.Valid() {
			m.scrollCtrl.ScrollToNode(cx, id, core.ScrollOptions{})
			m.hasRevealed = true
			m.lastRevealedRefKey = refKey
		}
		return nil
	})
	return m
}

func (m *tabsOverflowMenuComp) Build(cx *core.Cx) core.Element {
	p := m.props.Get(cx)
	th := cx.Theme()
	cm := resolveControlMetrics(th, cx.ControlSize(), cx.TextScale())
	items := make([]core.Element, 0, len(p.indices))
	for _, idx := range p.indices {
		if idx < 0 || idx >= len(p.tabs) {
			continue
		}
		tab := &p.tabs[idx]
		items = append(items, m.buildMenuItem(cm, p.mode, tab, idx == p.selIdx, p.onPick))
	}
	cardSB := core.NewStyle().
		Column().MinWidth(160).Padding(4).Gap(2).
		Radius(th.Radius).
		Border(1, core.ColorBorder).
		Background(core.ColorSurface).
		Elevation(core.ElevationFloating)
	sv := core.ScrollView(core.ScrollViewSpec{
		Axis:       core.ScrollAxisVertical,
		Controller: m.scrollCtrl,
		Child:      core.Div(items...).Style(core.NewStyle().Column().Gap(2).Build()),
	}).Style(core.NewStyle().MaxHeight(320).Build())
	card := core.Div(sv).Style(cardSB.Build())
	return core.RovingGroup(core.RovingOptions{
		Orientation:    core.RovingVertical,
		Boundary:       core.RovingWrap,
		HomeEnd:        core.RovingHomeEndEnabled,
		ActivateOnMove: false,
	}, core.WithSemantics(core.NewSemantics().Role(core.RoleMenu).Label(p.menuLabel).Build(), card))
}

func (m *tabsOverflowMenuComp) buildMenuItem(
	cm controlMetrics,
	mode TabOverflowMode,
	tab *tabProps,
	isSelected bool,
	onPick func(*core.Cx, string),
) core.Element {
	sb := core.NewStyle().
		Row().AlignItems(core.Center).Gap(cm.gap).
		MinHeight(max(cm.minHeight-4, 24)).PaddingX(8).Radius(4).
		TextColor(core.ColorText).FontSize(cm.fontSize).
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
	refKey := tab.refKey
	item := core.Div(body...).
		Disabled(tab.disabled).
		Focusable(!tab.disabled).
		Style(sb.Build())
	if mode == TabOverflowScrollMenu && isSelected {
		item.Ref(m.selectedRef)
	}
	if !tab.disabled && onPick != nil {
		item.OnClick(func(ecx *core.Cx) { onPick(ecx, refKey) })
	}
	sem := core.NewSemantics().Role(core.RoleMenuItem).Label(tab.title)
	if mode == TabOverflowScrollMenu {
		tri := core.TriStateFalse
		if isSelected {
			tri = core.TriStateTrue
		}
		sem = core.NewSemantics().Role(core.RoleMenuItemCheckbox).Label(tab.title).Checked(tri)
	}
	out := core.WithSemantics(sem.Build(), item)
	if mode == TabOverflowScrollMenu && isSelected && !tab.disabled {
		out = core.RovingActive(out)
	}
	return core.Keyed(refKey, out)
}

func (c *tabsComp) buildOverflowOverlay(cx *core.Cx, p *tabsProps, selIdx int) core.Element {
	if !c.isMenuOpen(cx, p) {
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
		DismissOnDisabled:     true,
		FocusOnOpen:           true,
		RestoreFocus:          true,
		OnDismiss: func(*core.Cx) {
			c.setMenuOpen(false, 0)
		},
		Content: func(ocx *core.Cx) core.Element {
			return c.buildOverflowMenuContent(ocx, selIdx)
		},
	})
}

func (c *tabsComp) buildOverflowMenuContent(cx *core.Cx, selIdx int) core.Element {
	p := c.props.Get(cx)
	var indices []int
	menuLabel := readStrings(cx).allTabs
	modeKey := "scroll_menu"
	if p.overflow == TabOverflowMenu {
		indices = c.overflowState.Collapsed(cx)
		menuLabel = readStrings(cx).moreTabs
		modeKey = "menu"
	} else {
		indices = make([]int, len(p.tabs))
		for i := range p.tabs {
			indices[i] = i
		}
	}
	mode := p.overflow
	return core.Keyed(modeKey, core.MountWith(tabsOverflowMenuProps{
		tabs:      p.tabs,
		selIdx:    selIdx,
		mode:      mode,
		indices:   indices,
		menuLabel: menuLabel,
		onPick: func(ecx *core.Cx, refKey string) {
			c.setMenuOpen(false, 0)
			c.selectTab(ecx, refKey, mode == TabOverflowScrollMenu)
		},
	}, newTabsOverflowMenuComp))
}

func barWrapStyle(vertical, hasAnyPanel bool) core.Style {
	sb := core.NewStyle().AlignItems(core.Center).Gap(2).
		DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5) })
	if hasAnyPanel {
		sb.Shrink(0)
	} else {
		sb.Grow(1).Shrink(1)
	}
	if vertical {
		sb.Column().AlignItems(core.Stretch).MinHeight(0)
	} else {
		sb.Row().MinWidth(0)
	}
	return sb.Build()
}

func (c *tabsComp) buildTabBar(
	cx *core.Cx,
	th *core.Theme,
	m controlMetrics,
	p *tabsProps,
	hasAnyPanel bool,
) core.Element {
	ind := c.effectiveIndicator(p)
	selIdx := tabIndexByKey(p.tabs, p.selected)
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
		return c.buildOverflowRowBar(cx, th, m, p, selIdx, ind, listSem.Build(), rovingOpts, hasAnyPanel)
	}
	return c.buildScrollBar(cx, th, m, p, selIdx, ind, listSem.Build(), rovingOpts, hasAnyPanel)
}

func (c *tabsComp) buildOverflowRowBar(
	cx *core.Cx,
	th *core.Theme,
	m controlMetrics,
	p *tabsProps,
	selIdx int,
	ind tabIndicatorOptions,
	listSem core.Semantics,
	rovingOpts core.RovingOptions,
	hasAnyPanel bool,
) core.Element {
	items := make([]core.OverflowItemSpec, len(p.tabs))
	for i := range p.tabs {
		tab := &p.tabs[i]
		selected := i == selIdx
		el := c.buildTabElement(cx, th, m, p, tab, selected, ind)
		items[i] = core.OverflowItemSpec{
			Kind:   core.OverflowItemNormal,
			Pinned: tab.pinned || selected,
			Child:  el,
		}
	}
	rowSB := core.NewStyle().Gap(2).Grow(1).Shrink(1).TextColor(core.ColorTextMuted).FontSize(m.fontSize)
	if p.vertical {
		rowSB.Column().AlignItems(core.Stretch).MinHeight(0)
	} else {
		rowSB.Row().AlignItems(core.Stretch).MinWidth(0).MinHeight(m.minHeight + 2)
	}
	trigger := core.RovingExclude(c.buildOverflowButton(cx, m, p))
	row := core.OverflowRow(core.OverflowRowSpec{
		Items:           items,
		OverflowTrigger: trigger,
		State:           c.overflowState,
	}).Disabled(p.disabled).Style(rowSB.Build())

	bar := core.RovingGroup(rovingOpts, core.OnKeyDown(c.handleKeyDown, core.WithSemantics(listSem, row)))
	ov := c.buildOverflowOverlay(cx, p, selIdx)
	// Always keep the same wrapper shape so toggling the overflow menu preserves focus and tab state.
	return core.Div(bar, ov).Disabled(p.disabled).Style(barWrapStyle(p.vertical, hasAnyPanel))
}

func (c *tabsComp) buildScrollBar(
	cx *core.Cx,
	th *core.Theme,
	m controlMetrics,
	p *tabsProps,
	selIdx int,
	ind tabIndicatorOptions,
	listSem core.Semantics,
	rovingOpts core.RovingOptions,
	hasAnyPanel bool,
) core.Element {
	children := make([]core.Element, len(p.tabs))
	for i := range p.tabs {
		tab := &p.tabs[i]
		children[i] = c.buildTabElement(cx, th, m, p, tab, i == selIdx, ind)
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
	mode := p.overflow
	sv := core.ScrollView(core.ScrollViewSpec{
		Axis:       axis,
		Controller: c.scrollCtrl,
		ScrollbarX: core.ScrollbarVisibilityHidden,
		ScrollbarY: core.ScrollbarVisibilityHidden,
		OnScroll: func(_ *core.Cx, info core.ScrollInfo) {
			c.updateScrollOverflow(info, vertical, mode)
		},
		Child: listEl,
	}).Disabled(p.disabled).Style(scrollSB.Build())

	if p.overflow != TabOverflowScrollMenu {
		return core.Div(sv).Disabled(p.disabled).Style(barWrapStyle(p.vertical, hasAnyPanel))
	}
	var btn core.Element
	if c.scrollOverflow.Get(cx) {
		btn = c.buildOverflowButton(cx, m, p)
	}
	ov := c.buildOverflowOverlay(cx, p, selIdx)
	return core.Div(sv, btn, ov).Disabled(p.disabled).Style(barWrapStyle(p.vertical, hasAnyPanel)).
		OnSizeChange(func(_ *core.Cx, sz core.Size) {
			c.lastWrapSize = sz
			c.hasWrapSize = true
			c.updateScrollOverflow(c.scrollCtrl.Info(), vertical, mode)
		})
}

func (c *tabsComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	th := cx.Theme()
	m := resolveControlMetrics(th, cx.ControlSize(), cx.TextScale())

	hasAnyPanel := false
	for i := range p.tabs {
		if p.tabs[i].hasPanel {
			hasAnyPanel = true
			break
		}
	}
	selIdx := tabIndexByKey(p.tabs, p.selected)

	bar := c.buildTabBar(cx, th, m, &p, hasAnyPanel)
	if !hasAnyPanel {
		rootSB := core.NewStyle().Shrink(0)
		if p.vertical {
			rootSB.Column().AlignItems(core.Stretch)
		} else {
			rootSB.Row().AlignItems(core.Stretch)
		}
		root := core.Div(bar)
		return applyRootVisual(root, rootSB.Build(), p.common)
	}

	var panelBody core.Element
	panelSem := core.NewSemantics().Role(core.RoleTabPanel)
	if selIdx >= 0 {
		selTab := &p.tabs[selIdx]
		if selTab.hasPanel {
			panelBody = core.Keyed(selTab.refKey, selTab.panel)
		}
		panelSem.LabelledBy(c.tabRefFor(cx, selTab.refKey))
	}
	panelEl := core.WithSemantics(panelSem.Build(), core.Div(panelBody).Style(
		core.NewStyle().Grow(1).Shrink(1).MinWidth(0).MinHeight(0).Build(),
	))

	rootSB := core.NewStyle().AlignItems(core.Stretch)
	if p.vertical {
		rootSB.Row()
	} else {
		rootSB.Column()
	}
	root := core.Div(bar, panelEl)
	return applyRootVisual(root, rootSB.Build(), p.common)
}

// Element freezes the Tabs builder into an immutable core.Element.
func (e *TabsElement) Element() core.Element {
	if e == nil {
		return nil
	}
	tabs := make([]tabProps, len(e.tabs))
	rawKeys := make([]string, len(e.tabs))
	for i := range e.tabs {
		tabs[i] = e.tabs[i]
		rawKeys[i] = tabs[i].key
	}
	refKeys := disambiguateKeys(rawKeys)
	for i := range tabs {
		tabs[i].refKey = refKeys[i]
	}
	p := tabsProps{
		common:                  e.common.freeze(),
		tabs:                    tabs,
		selected:                e.selected,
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
