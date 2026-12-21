package ui

import (
	"math"
	"runtime"
	"slices"
	"unique"

	"github.com/linuxsong/ambi/internal/platform"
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
	tabs      []tabItem
	selected  string
	onSelect  func(cx *Cx, key string)
	onClose   func(cx *Cx, key string)
	onReorder func(cx *Cx, key string, toIndex int)
	tabMenu   func(cx *Cx, key string) []MenuItem

	parts                   *tabsParts
	indicator               tabIndicatorOptions
	overflow                TabOverflowMode
	vertical                bool
	disableMiddleClickClose bool
}

// TabOverflowMode controls how Tabs handles tabs that exceed the available
// main-axis space.
type TabOverflowMode uint8

const (
	TabOverflowScroll     TabOverflowMode = iota // default: scroll only
	TabOverflowScrollMenu                        // scroll + dropdown menu button when overflowing
	TabOverflowMenu                              // collapse non-fitting tabs into "More tabs" menu
)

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
	pinned     bool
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

// Pinned keeps the tab visible when Tabs uses TabOverflowMenu and restricts
// reordering to the pinned zone.
func (t *TabElement) Pinned(pinned bool) *TabElement { t.pinned = pinned; return t }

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

// OnReorder enables dragging tabs and Alt+arrow keyboard reordering.
// toIndex is the tab's final 0-based index after removing it from its old
// slot, so callers can delete then insert at toIndex without adjustment.
func (t *TabsElement) OnReorder(fn func(cx *Cx, key string, toIndex int)) *TabsElement {
	t.onReorder = fn
	return t
}

// MiddleClickClose controls whether middle-clicking a closable tab invokes
// OnClose. It defaults to true. Setting it to false keeps the close button and
// keyboard close shortcut (Delete, and Backspace on macOS) enabled.
func (t *TabsElement) MiddleClickClose(enabled bool) *TabsElement {
	t.disableMiddleClickClose = !enabled
	return t
}

// Vertical lays out the tab bar vertically with Up/Down navigation, full-width
// tabs, vertical orientation semantics, and a default TabIndicatorEnd bar.
func (t *TabsElement) Vertical() *TabsElement {
	t.vertical = true
	return t
}

// Overflow selects how tabs exceeding the bar's main-axis space are handled.
// TabOverflowScroll is the default and preserves existing behavior.
func (t *TabsElement) Overflow(mode TabOverflowMode) *TabsElement {
	t.overflow = mode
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
	TabIndicatorBottom TabIndicatorPosition = iota // default for horizontal tabs
	TabIndicatorTop
	TabIndicatorStart // vertical tabs: leading edge (left in LTR, right in RTL)
	TabIndicatorEnd   // vertical tabs: trailing edge (right in LTR, left in RTL); default for vertical tabs
)

// TabIndicatorWidth controls which part of a tab the indicator spans.
type TabIndicatorWidth uint8

const (
	TabIndicatorFullWidth    TabIndicatorWidth = iota // default
	TabIndicatorContentWidth                          // icon and title or custom content
)

type tabIndicatorOptions struct {
	color                                       Color
	thickness, radius                           float32
	position                                    TabIndicatorPosition
	width                                       TabIndicatorWidth
	hasColor, hasThickness, hasPosition, hidden bool
	vertical                                    bool
}

// IndicatorPosition places the selection indicator at the bottom (default for
// horizontal tabs), top, start, or end (default for vertical tabs).
func (t *TabsElement) IndicatorPosition(position TabIndicatorPosition) *TabsElement {
	t.indicator.position, t.indicator.hasPosition = position, true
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

// tabsState remembers which selection was last scrolled into view and the
// measured overflow state for TabOverflowScrollMenu and TabOverflowMenu.
type tabsState struct {
	revealed      string
	direction     LayoutDirection
	overflowing   bool    // TabOverflowScrollMenu: scrollSpan > 0.5
	overflowCount int     // TabOverflowMenu: trailing non-priority tabs collapsed into menu
	fitSig        uint64  // hash of mode, axis, selected key, and tab metadata
	lastAvail     float32 // last measured wrapper main-axis size (logical px)
	relayoutGen   uint64  // frame generation for relayoutCount cap
	relayoutCount uint8   // capped at < 2 per frame to prevent ping-pong
}

type scopedElement struct {
	el    Element
	scope string
}

func (scopedElement) isElement() {}

type tabsBuildState struct {
	reveals  []tabReveal
	measures []tabsMeasureTask
}

func (b *builder) ensureTabsBuild() *tabsBuildState {
	if b.tabsBuild == nil {
		b.tabsBuild = &tabsBuildState{}
	}
	return b.tabsBuild
}

func (b *builder) tabsMeasureLen() int {
	if b.tabsBuild == nil {
		return 0
	}
	return len(b.tabsBuild.measures)
}

func (b *builder) resetTabsMeasures(start int) {
	if b.tabsBuild == nil || start >= len(b.tabsBuild.measures) {
		return
	}
	clear(b.tabsBuild.measures[start:])
	b.tabsBuild.measures = b.tabsBuild.measures[:start]
}

type tabsMeasureTask struct {
	bar      *node
	wrapper  *node
	fullID   string
	mode     TabOverflowMode
	vertical bool
	selected string
	sig      uint64
	pinned   []bool
}

func readTabsState(w *windowRuntime, fullID string) *tabsState {
	if w == nil || fullID == "" {
		return nil
	}
	st := w.states[fullID]
	if st == nil {
		return nil
	}
	ts, _ := st.comp.(*tabsState)
	return ts
}

func ensureTabsState(st *elemState) *tabsState {
	ts, _ := st.comp.(*tabsState)
	if ts == nil {
		ts = &tabsState{}
		st.comp = ts
	}
	return ts
}

const tabsBarSet0 = sGapX | sGapY |
	sAlignItems | sAlignContent | sJustify |
	sOverflowX | sOverflowY | sScrollbarVisibility |
	sCursor |
	sTransition | sDelay | sEase |
	sLayoutAnim | sLayoutKey | sEnter | sExit | sEnterTiming | sExitTiming

// splitTabsWrappedStyle partitions caller style between the anonymous wrapper
// (outer geometry, borders, background, padding, inherited typography) and the
// identified focusable RoleTabList bar (inner alignment, gap, scroll, cursor,
// and transition/motion properties). Every cleared bit clears its field and
// canonicalizes the motion handle to preserve Style value equality.
func splitTabsWrappedStyle(src *Style) (wrapStyle, barStyle Style) {
	wrapStyle = *src
	wrapStyle.set[0] &^= tabsBarSet0
	wrapStyle.gapX, wrapStyle.gapY = 0, 0
	wrapStyle.alignItems, wrapStyle.alignCont, wrapStyle.justify = 0, 0, 0
	wrapStyle.overflowX, wrapStyle.overflowY = 0, 0
	wrapStyle.scrollbarVisibility = 0
	wrapStyle.cursor = 0
	wrapStyle.transition, wrapStyle.delay = 0, 0
	wrapStyle.ease = 0
	if src.motion != (unique.Handle[motionStyle]{}) {
		wrapStyle.setMotion(src.motionValues().keep(wrapStyle.set[0]))
	}

	barSet0 := src.set[0] & tabsBarSet0
	barStyle.set[0] = barSet0
	if barSet0&sGapX != 0 {
		barStyle.gapX = src.gapX
	}
	if barSet0&sGapY != 0 {
		barStyle.gapY = src.gapY
	}
	if barSet0&sAlignItems != 0 {
		barStyle.alignItems = src.alignItems
	}
	if barSet0&sAlignContent != 0 {
		barStyle.alignCont = src.alignCont
	}
	if barSet0&sJustify != 0 {
		barStyle.justify = src.justify
	}
	if barSet0&sOverflowX != 0 {
		barStyle.overflowX = src.overflowX
	}
	if barSet0&sOverflowY != 0 {
		barStyle.overflowY = src.overflowY
	}
	if barSet0&sScrollbarVisibility != 0 {
		barStyle.scrollbarVisibility = src.scrollbarVisibility
	}
	if barSet0&sCursor != 0 {
		barStyle.cursor = src.cursor
	}
	if barSet0&sTransition != 0 {
		barStyle.transition = src.transition
	}
	if barSet0&sDelay != 0 {
		barStyle.delay = src.delay
	}
	if barSet0&sEase != 0 {
		barStyle.ease = src.ease
	}
	if barSet0&motionBits != 0 && src.motion != (unique.Handle[motionStyle]{}) {
		barStyle.setMotion(src.motionValues().keep(barSet0))
	}
	return wrapStyle, barStyle
}

func hashTabsFit(b *builder, e *TabsElement, wrapStyle, barStyle *Style, ts textStyle) uint64 {
	const (
		offset64 uint64 = 14695981039346656037
		prime64  uint64 = 1099511628211
	)
	h := offset64
	mixByte := func(v byte) {
		h ^= uint64(v)
		h *= prime64
	}
	mixU32 := func(v uint32) {
		mixByte(byte(v))
		mixByte(byte(v >> 8))
		mixByte(byte(v >> 16))
		mixByte(byte(v >> 24))
	}
	mixBool := func(v bool) {
		if v {
			mixByte(1)
		} else {
			mixByte(0)
		}
	}
	mixStr := func(s string) {
		for i := range len(s) {
			mixByte(s[i])
		}
		mixByte(0)
	}
	mixByte(byte(e.overflow))
	mixBool(e.vertical)
	mixStr(e.selected)
	mixBool(e.onClose != nil)
	mixBool(e.parts != nil)
	mixU32(math.Float32bits(b.th.FontSize))
	mixU32(math.Float32bits(b.th.ControlHeight))
	mixByte(byte(b.resolveControlSize(&e.style)))
	mixU32(math.Float32bits(b.effectiveTextScale()))
	mixStr(b.th.FontFamily.id.String())
	mixU32(math.Float32bits(barStyle.gapX))
	mixU32(math.Float32bits(barStyle.gapY))
	mixU32(math.Float32bits(wrapStyle.fontSize))
	mixByte(byte(wrapStyle.textRole))
	mixBool(wrapStyle.set[1]&sTextScaleFixed != 0)
	mixBool(wrapStyle.textScaleFixed)
	mixU32(math.Float32bits(ts.size))
	mixBool(ts.fixedTextScale)
	for _, tab := range e.tabs {
		mixStr(tab.key)
		mixStr(tab.title)
		var flags byte
		if tab.pinned() {
			flags |= 1
		}
		if tab.disabled() {
			flags |= 2
		}
		if e.onClose != nil && (tab.custom == nil || !tab.custom.fixed) {
			flags |= 4
		}
		if tab.custom != nil && tab.custom.icon != nil {
			flags |= 8
		}
		if tab.custom != nil && tab.custom.content != nil {
			flags |= 16
		}
		mixByte(flags)
	}
	return h
}

func tabOverflowPlan(tabs []tabItem, selected string, overflowCount int) (visible, hidden []int) {
	if overflowCount <= 0 {
		all := make([]int, len(tabs))
		for i := range tabs {
			all[i] = i
		}
		return all, nil
	}
	normalCount := 0
	for _, tab := range tabs {
		if !tab.pinned() && tab.key != selected {
			normalCount++
		}
	}
	keepNormal := max(0, normalCount-overflowCount)
	seenNormal := 0
	for i, tab := range tabs {
		if tab.pinned() || tab.key == selected {
			visible = append(visible, i)
			continue
		}
		if seenNormal < keepNormal {
			visible = append(visible, i)
		} else {
			hidden = append(hidden, i)
		}
		seenNormal++
	}
	return visible, hidden
}

func (t *TabsElement) lowerTabsOverflow(b *builder, fullID string, indices []int, barDisabled bool) *ButtonElement {
	label := b.appStrings().AllTabs
	if t.overflow == TabOverflowMenu {
		label = b.appStrings().MoreTabs
	}
	onSelect := t.onSelect
	selected := t.selected
	items := make([]MenuItem, 0, len(indices))
	for _, idx := range indices {
		tab := t.tabs[idx]
		key := tab.key
		disabled := tab.disabled()
		item := MenuItem{
			ID:       key,
			Title:    tab.title,
			Disabled: disabled,
			OnSelect: func(cx *Cx) {
				if disabled {
					return
				}
				if ts := readTabsState(cx.w, fullID); ts != nil {
					ts.revealed = ""
					cx.w.markDirty()
				}
				if key != selected && onSelect != nil {
					onSelect(cx, key)
				}
			},
		}
		if t.overflow == TabOverflowScrollMenu {
			item = MenuCheckboxItem(key == selected, item)
		}
		items = append(items, item)
	}
	btn := Button("overflow", "").Icon(IconChevronDown).Subtle().Label(label).Disabled(barDisabled).Shrink(0)
	if t.vertical {
		btn.AlignSelf(Stretch)
	} else {
		btn.AlignSelf(Center)
	}
	btn.Menu(items...)
	return btn
}

func (t *TabsElement) effectiveIndicator() tabIndicatorOptions {
	opt := t.indicator
	if t.vertical {
		opt.vertical = true
		if !opt.hasPosition {
			opt.position = TabIndicatorEnd
		}
	}
	return opt
}

type tabResolvedStyles struct {
	normalStyle, selectedStyle       Style
	normal, selected                 *Style
	closableNormal, closableSelected *Style
	closeDef                         *Style
	closeDefStates                   stateStyles
	closePart                        preparedPartStyle
	tabStates                        stateStyles
	hover, disabled                  []func(*Style)
	menuOpener                       menuOpenerKind
}

func (t *TabsElement) lowerTabStyles(b *builder, id string, sel int, barDisabled bool) tabResolvedStyles {
	th := b.th
	var tabPS, closePS PartStyle
	var tabStates, closeStates stateStyles
	if t.parts != nil {
		tabPS, closePS = t.parts.tab, t.parts.close
		tabStates, closeStates = t.parts.tabStates, t.parts.closeStates
	}
	res := tabResolvedStyles{
		tabStates:  tabStates,
		menuOpener: menuOpenerTab,
		hover:      []func(*Style){func(s *Style) { s.Background(th.SurfaceHover).TextColor(th.Text) }},
		disabled:   []func(*Style){func(s *Style) { s.Opacity(0.5).Cursor(CursorDefault) }},
	}
	if barDisabled {
		res.menuOpener = menuOpenerBlockedTab
		// The bar fades as a whole: its tabs only drop the pointer.
		res.disabled = []func(*Style){func(s *Style) { s.Cursor(CursorDefault) }}
	}
	if tabPS.Base != nil || (sel >= 0 && tabPS.Selected != nil) {
		res.normalStyle = evalPartStyle(b.w, "tab style:"+id, Style{}, tabPS.Base)
		res.selectedStyle = res.normalStyle
		if sel >= 0 {
			res.selectedStyle = evalPartStyle(b.w, "selected tab style:"+id, res.normalStyle, tabPS.Selected)
		}
	}
	m := b.controlMetrics(&t.style)
	normal, selected := &Style{}, &Style{}
	normal.Row().AlignItems(Center).Gap(max(4, m.gap-2)).PaddingStart(m.buttonPadX).PaddingEnd(m.buttonPadX).Shrink(0).Cursor(CursorPointer)
	if t.vertical {
		normal.MinHeight(m.minHeight)
	} else {
		normal.MaxWidth(220)
	}
	*selected = *normal
	selected.Background(th.Surface).TextColor(th.Text)
	res.normal, res.selected = normal, selected
	if t.onClose == nil {
		return res
	}
	base, active := *normal, *selected
	res.closableNormal, res.closableSelected = base.PaddingEnd(6), active.PaddingEnd(6)
	res.closeDef = &Style{}
	res.closeDef.Size(18).Shrink(0).Radius(th.RadiusSmall).AlignItems(Center).JustifyContent(Center)
	res.closeDefStates.hover = []func(*Style){func(s *Style) { s.Background(th.SurfaceActive) }}
	if !closePS.isZero() {
		res.closePart = preparedPartStyle{
			base:   evalPartStyle(b.w, "tab close style:"+id, Style{}, closePS.Base),
			states: closeStates,
		}
	}
	return res
}

func (t *TabsElement) lowerTabsKeyDown(scope string, sel int, visible []int, pick func(*Cx, int)) func(*Cx, KeyEvent) bool {
	onClose, onReorder, tabs, barID, vertical := t.onClose, t.onReorder, t.tabs, t.id, t.vertical
	return func(cx *Cx, e KeyEvent) bool {
		if e.Mods == ModAlt {
			return tryTabKeyReorder(cx, e, scope, barID, tabs, sel, vertical, onReorder)
		}
		n := len(visible)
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
		i := slices.Index(visible, sel)
		step := 1
		key := e.Key
		if !vertical {
			key = cx.LayoutDirection().logicalHorizontalKey(key)
		}
		prevKey, nextKey := KeyLeft, KeyRight
		if vertical {
			prevKey, nextKey = KeyUp, KeyDown
		}
		switch key {
		case prevKey:
			step = -1
			if i < 0 {
				i = n
			}
		case nextKey:
		case KeyHome:
			i = -1
		case KeyEnd:
			i, step = n, -1
		default:
			return false
		}
		for range n {
			i = (i + step + n) % n
			if idx := visible[i]; !tabs[idx].disabled() {
				pick(cx, idx)
				break
			}
		}
		return true
	}
}

func (t *TabsElement) lowerTabItem(b *builder, barID string, i, sel int, tab tabItem, rs *tabResolvedStyles, barDisabled bool, pick func(*Cx, int)) *DivElement {
	key := tab.key
	onClose := t.onClose
	closable := onClose != nil && (tab.custom == nil || !tab.custom.fixed)
	el := Div().ID(key).Role(RoleTab).Label(tab.title).Selected(i == sel).Disabled(tab.disabled()).
		OnClick(func(cx *Cx) { pick(cx, i) })
	el.selectRow = true // selecting a tab changes no data: Agents need Interact only
	if t.onReorder != nil && !barDisabled && !tab.disabled() && t.id != "" {
		el.Draggable(tabDragData{
			tabsID:   barID,
			key:      key,
			label:    tab.title,
			vertical: t.vertical,
			pinned:   tab.pinned(),
		})
	}
	if t.tabMenu != nil {
		tabMenu := t.tabMenu
		el.ContextMenu(func(cx *Cx) []MenuItem { return tabMenu(cx, key) })
		el.menu.opener = rs.menuOpener
	}
	if i == sel {
		el.defaults, el.style = rs.selected, rs.selectedStyle
		if closable {
			el.defaults = rs.closableSelected
		}
	} else {
		el.defaults, el.style = rs.normal, rs.normalStyle
		if closable {
			el.defaults = rs.closableNormal
		}
		el.defStates.hover = rs.hover
		el.st.hover = rs.tabStates.hover
	}
	el.st.active = rs.tabStates.active
	el.st.focus = rs.tabStates.focus
	if el.disabled || barDisabled {
		el.defStates.disabled = rs.disabled
	}
	if el.disabled {
		el.st.disabled = rs.tabStates.disabled
	}
	if custom := tab.custom; custom != nil {
		el.Tooltip(custom.tooltip)
		if custom.icon != nil {
			el.Child(Icon(custom.icon).Shrink(0))
		}
	}
	if tab.custom != nil && tab.custom.content != nil {
		content := Div().Row().AlignItems(Center).Shrink(1).MinWidth(0).
			OverflowHidden().Child(tab.custom.content)
		if t.vertical {
			content.Grow(1)
		} else {
			content.AlignSelf(Stretch)
		}
		content.presentational = true
		el.Child(content)
	} else {
		label := Text(tab.title).Truncate()
		if t.vertical {
			label.Grow(1).MinWidth(0)
		}
		el.Child(label)
	}
	if closable {
		if !t.disableMiddleClickClose {
			el.onMiddle = func(cx *Cx) { onClose(cx, key) }
		}
		closeBtn := Div().ID("close").DragIgnore().
			Role(RoleButton).Label(b.appStrings().CloseTab(tab.title)).
			OnClick(func(cx *Cx) { onClose(cx, key) }).
			Child(Icon(IconClose).FontSize(12))
		closeBtn.defaults = rs.closeDef
		closeBtn.defStates = rs.closeDefStates
		rs.closePart.applyTo(closeBtn)
		el.Child(closeBtn)
	}
	return el
}

// inherited reports whether an ancestor disables the bar.
func (t *TabsElement) lowerTabs(b *builder, scope string, inherited bool) (*DivElement, int) {
	return t.lowerTabsWithIndices(b, scope, inherited, nil, false, Style{})
}

func (t *TabsElement) lowerTabsWithIndices(b *builder, scope string, inherited bool, visible []int, wrapped bool, barStyle Style) (*DivElement, int) {
	th := b.th
	m := b.controlMetrics(&t.style)
	barBase := t.base
	if wrapped {
		barBase.style = barStyle
	}
	d := &DivElement{base: barBase, focusable: true}
	d.role = RoleTabList
	def := &Style{}
	if t.vertical {
		def.Column().AlignItems(Stretch).Gap(2).Shrink(0).OverflowYScroll().
			ScrollbarVisibilityY(ScrollbarVisibilityHidden)
		if wrapped {
			def.Grow(1).MinHeight(0)
		} else {
			def.TextColor(th.TextMuted).applyControlBodyDefaults(m.fontSize)
		}
		d.ownAttrs().orientation = semanticOrientationVertical
	} else {
		def.Row().AlignItems(Stretch).Gap(2).Shrink(0).OverflowXScroll().
			ScrollbarVisibilityX(ScrollbarVisibilityHidden)
		if wrapped {
			def.Grow(1).MinWidth(0)
		} else {
			def.MinHeight(m.minHeight + 2).TextColor(th.TextMuted).applyControlBodyDefaults(m.fontSize)
		}
	}
	d.defaults = def
	d.defStates = stateStyles{disabled: []func(*Style){func(s *Style) { s.Opacity(0.5) }}}

	sel := -1
	for i, tab := range t.tabs {
		if tab.key == t.selected {
			sel = i
		}
	}
	if visible == nil {
		visible = make([]int, len(t.tabs))
		for i := range t.tabs {
			visible[i] = i
		}
	}
	onSelect, tabs := t.onSelect, t.tabs
	pick := func(cx *Cx, i int) {
		if onSelect != nil && i != sel && !tabs[i].disabled() {
			onSelect(cx, tabs[i].key)
		}
	}
	d.onKeyDown = t.lowerTabsKeyDown(scope, sel, visible, pick)
	id := joinID(scope, t.id)
	barDisabled := inherited || t.disabled
	rs := t.lowerTabStyles(b, id, sel, barDisabled)
	for _, i := range visible {
		d.children = append(d.children, t.lowerTabItem(b, id, i, sel, t.tabs[i], &rs, barDisabled, pick))
	}
	return d, sel
}

type tabReorderEntry struct {
	key      string
	pinned   bool
	disabled bool
}

type tabReorderSpec struct {
	vertical  bool
	tabs      []tabReorderEntry
	onReorder func(cx *Cx, key string, toIndex int)
}

func (s *tabReorderSpec) equalValues(other *tabReorderSpec) bool {
	if s == nil || other == nil {
		return s == other
	}
	return s.vertical == other.vertical &&
		(s.onReorder != nil) == (other.onReorder != nil) &&
		slices.Equal(s.tabs, other.tabs)
}

type tabReorderStatus uint8

const (
	tabReorderInvalidSession tabReorderStatus = iota
	tabReorderNoTarget
	tabReorderValid
)

type tabDragData struct {
	tabsID   string
	key      string
	label    string
	vertical bool
	pinned   bool
}

func tabReorderIndex(entries []tabReorderEntry, key string) int {
	for i := range entries {
		if entries[i].key == key {
			return i
		}
	}
	return -1
}

func findTabInBar(f *frame, bar, hit *node) *node {
	for n := hit; n != nil && n != bar; n = f.parent(n) {
		if n.role == RoleTab && f.parent(n) == bar {
			return n
		}
	}
	return nil
}

func tabInsertionIndicator(r, clip Rect, vertical, after bool, dir LayoutDirection) dragIndicator {
	if vertical {
		y := r.Y
		if after {
			y = r.Y + r.Height
		}
		return dragIndicator{
			active:   true,
			kind:     indicatorLine,
			rect:     Rect{X: r.X, Y: y - 1, Width: r.Width, Height: 2},
			clip:     clip,
			startDot: true,
			vertical: false,
		}
	}
	x := r.X
	if (dir == LayoutDirectionRightToLeft) != after {
		x = r.X + r.Width
	}
	return dragIndicator{
		active:   true,
		kind:     indicatorLine,
		rect:     Rect{X: x - 1, Y: r.Y, Width: 2, Height: r.Height},
		clip:     clip,
		startDot: true,
		vertical: true,
	}
}

func (w *windowRuntime) resolveTabReorder(f *frame, drag tabDragData, hit *node, p Point) (*tabReorderSpec, int, int, dragIndicator, tabReorderStatus) {
	bar := f.byID.get(drag.tabsID)
	if bar == nil || bar.isHidden() || bar.disabled || f.blocked(bar) {
		return nil, 0, 0, dragIndicator{}, tabReorderInvalidSession
	}
	spec := f.tabReorders[bar.nodeBuild]
	if spec == nil || spec.onReorder == nil || spec.vertical != drag.vertical {
		return nil, 0, 0, dragIndicator{}, tabReorderInvalidSession
	}
	fromIdx := tabReorderIndex(spec.tabs, drag.key)
	if fromIdx < 0 || spec.tabs[fromIdx].pinned != drag.pinned || spec.tabs[fromIdx].disabled {
		return nil, 0, 0, dragIndicator{}, tabReorderInvalidSession
	}
	targetTab := findTabInBar(f, bar, hit)
	if targetTab == nil || targetTab.isHidden() {
		return nil, 0, 0, dragIndicator{}, tabReorderNoTarget
	}
	targetIdx := tabReorderIndex(spec.tabs, lastIDSegment(targetTab.id))
	if targetIdx < 0 || spec.tabs[targetIdx].pinned != drag.pinned {
		return nil, 0, 0, dragIndicator{}, tabReorderNoTarget
	}
	for i := min(fromIdx, targetIdx); i <= max(fromIdx, targetIdx); i++ {
		if spec.tabs[i].pinned != drag.pinned {
			return nil, 0, 0, dragIndicator{}, tabReorderNoTarget
		}
	}
	local := f.local(targetTab, p)
	sz := targetTab.localSize(f.scale)
	after := columnDropAfter(local.X, sz.Width, targetTab.ts.layoutDirection)
	if drag.vertical {
		after = local.Y >= sz.Height/2
	}
	rawSlot := targetIdx
	if after {
		rawSlot++
	}
	toIdx := rawSlot
	if fromIdx < rawSlot {
		toIdx--
	}
	clip := f.windowBounds(bar).Intersect(f.window(bar).clip)
	ind := tabInsertionIndicator(f.windowBounds(targetTab), clip, drag.vertical, after, targetTab.ts.layoutDirection)
	return spec, fromIdx, toIdx, ind, tabReorderValid
}

func (w *windowRuntime) updateTabDragIndicator(d *dndState, drag tabDragData, hit *node, p Point) {
	if w.presented == nil {
		w.cancelDrag()
		return
	}
	_, fromIdx, toIdx, ind, status := w.resolveTabReorder(w.presented, drag, hit, p)
	switch status {
	case tabReorderInvalidSession:
		w.cancelDrag()
	case tabReorderNoTarget:
		d.indicator = dragIndicator{}
	case tabReorderValid:
		if toIdx == fromIdx {
			d.indicator = dragIndicator{}
			return
		}
		d.indicator = ind
	}
}

func (w *windowRuntime) finishTabDragRelease(d *dndState, drag tabDragData, p Point) bool {
	if !w.dragStillActive(d) || w.buttonCanceled(platform.PointerButtonPrimary) || w.presented == nil {
		if w.interact.dnd == d {
			w.cancelDrag()
		}
		return true
	}
	f := w.presented
	spec, fromIdx, toIdx, _, status := w.resolveTabReorder(f, drag, f.hitTest(p), p)
	w.cancelDrag()
	if w.inputRevoked() || w.buttonCanceled(platform.PointerButtonPrimary) || status != tabReorderValid || toIdx == fromIdx {
		return true
	}
	bar := f.byID.get(drag.tabsID)
	if bar == nil {
		return true
	}
	if ts := readTabsState(w, drag.tabsID); ts != nil {
		ts.revealed = ""
	}
	spec.onReorder(w.nodeContext(bar), drag.key, toIdx)
	w.afterHandler(bar.owner, causeEvent, bar.id)
	return true
}

func tryTabKeyReorder(cx *Cx, e KeyEvent, scope, barID string, tabs []tabItem, sel int, vertical bool, onReorder func(*Cx, string, int)) bool {
	if onReorder == nil || sel < 0 || barID == "" || tabs[sel].disabled() {
		return false
	}
	key := e.Key
	if !vertical {
		key = cx.LayoutDirection().logicalHorizontalKey(key)
	}
	prevKey, nextKey := KeyLeft, KeyRight
	if vertical {
		prevKey, nextKey = KeyUp, KeyDown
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
	if to < 0 || to >= len(tabs) || tabs[to].pinned() != tabs[sel].pinned() {
		return true
	}
	fullID := joinID(scope, barID)
	if ts := readTabsState(cx.w, fullID); ts != nil {
		ts.revealed = ""
	}
	onReorder(cx, tabs[sel].key, to)
	cx.w.announce(cx.w.app.resolvedStrings().MovedItemAnnouncement(tabs[sel].title, to+1, len(tabs)), LivePolite)
	return true
}

func (b *builder) attachTabsMetadata(e *TabsElement, bar *node, selected int) {
	if e.tabMenu != nil {
		bar.menuOpener = menuOpenerTabList
	}
	ind := e.effectiveIndicator()
	if !ind.hidden {
		bar.decoration = decorationTabIndicator
		if ind != (tabIndicatorOptions{}) {
			if b.f.tabIndicators == nil {
				b.f.tabIndicators = make(map[*nodeBuild]tabIndicatorOptions)
			}
			b.f.tabIndicators[bar.nodeBuild] = ind
		}
	}
	if e.onReorder != nil && bar.id != "" && !bar.disabled {
		entries := make([]tabReorderEntry, len(e.tabs))
		for i, tab := range e.tabs {
			entries[i] = tabReorderEntry{key: tab.key, pinned: tab.pinned(), disabled: tab.disabled()}
		}
		if b.f.tabReorders == nil {
			b.f.tabReorders = make(map[*nodeBuild]*tabReorderSpec)
		}
		b.f.tabReorders[bar.nodeBuild] = &tabReorderSpec{
			vertical:  e.vertical,
			tabs:      entries,
			onReorder: e.onReorder,
		}
	}
	if selected >= 0 {
		tb := b.ensureTabsBuild()
		tb.reveals = append(tb.reveals, tabReveal{bar: bar, selected: e.selected})
	}
}

func (b *builder) buildTabs(e *TabsElement, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	b.noViewReuse()
	prevFixedTS := b.fixedTextScale
	b.fixedTextScale = ts.fixedTextScale
	defer func() { b.fixedTextScale = prevFixedTS }()
	if e.overflow == TabOverflowScroll || e.id == "" {
		d, selected := e.lowerTabs(b, scope, disabled)
		n := b.buildDiv(d, parent, owner, scope, ts, disabled)
		if n == nil {
			return nil
		}
		b.attachTabsMetadata(e, n, selected)
		return n
	}
	fullID := joinID(scope, e.id)
	for _, tab := range e.tabs {
		if tab.key == "overflow" {
			b.errorf("Tabs %q has tab key %q, which conflicts with the overflow button ID", fullID, "overflow")
			return nil
		}
	}
	st := readTabsState(b.w, fullID)
	wrapStyle, barStyle := splitTabsWrappedStyle(&e.base.style)
	sig := hashTabsFit(b, e, &wrapStyle, &barStyle, ts)
	var visible, hidden []int
	var showBtn bool
	if e.overflow == TabOverflowScrollMenu {
		visible, _ = tabOverflowPlan(e.tabs, e.selected, 0)
		hidden = visible
		showBtn = st != nil && st.overflowing
	} else {
		overflowCount := 0
		if st != nil {
			overflowCount = st.overflowCount
		}
		visible, hidden = tabOverflowPlan(e.tabs, e.selected, overflowCount)
		showBtn = len(hidden) > 0
	}
	d, selected := e.lowerTabsWithIndices(b, scope, disabled, visible, true, barStyle)
	m := b.controlMetrics(&e.style)
	wrapDef := &Style{}
	if e.vertical {
		wrapDef.Column().AlignItems(Stretch).Shrink(0).TextColor(b.th.TextMuted).applyControlBodyDefaults(m.fontSize)
	} else {
		wrapDef.Row().AlignItems(Stretch).Shrink(0).MinHeight(m.minHeight + 2).
			TextColor(b.th.TextMuted).applyControlBodyDefaults(m.fontSize)
	}
	wrapper := &DivElement{
		defaults: wrapDef,
		children: []Element{d},
	}
	wrapper.style = wrapStyle
	wrapper.private = e.private
	if showBtn {
		btn := e.lowerTabsOverflow(b, fullID, hidden, disabled || e.disabled)
		wrapper.children = append(wrapper.children, scopedElement{el: btn, scope: fullID})
	}
	wn := b.buildDiv(wrapper, parent, owner, scope, ts, disabled)
	if wn == nil || len(wn.children) == 0 {
		return wn
	}
	bar := wn.children[0]
	b.attachTabsMetadata(e, bar, selected)
	pinned := make([]bool, len(e.tabs))
	for i, tab := range e.tabs {
		pinned[i] = tab.pinned()
	}
	tb := b.ensureTabsBuild()
	tb.measures = append(tb.measures, tabsMeasureTask{
		bar:      bar,
		wrapper:  wn,
		fullID:   fullID,
		mode:     e.overflow,
		vertical: e.vertical,
		selected: e.selected,
		sig:      sig,
		pinned:   pinned,
	})
	return wn
}

func tabChildMainSize(child *node, zoom float32, vertical bool) float32 {
	if vertical {
		return child.bounds.Height/zoom + child.style.margin[0] + child.style.margin[2]
	}
	return child.bounds.Width/zoom + child.style.margin[1] + child.style.margin[3]
}

func tabsContentMainSize(bar *node, vertical bool) float32 {
	zoom := bar.zoom
	if zoom <= 0 {
		zoom = 1
	}
	gap := bar.style.gapX
	l, top, r, bot := bar.contentInsets()
	total := l + r
	if vertical {
		gap = bar.style.gapY
		total = top + bot
	}
	for i, child := range bar.children {
		if i > 0 {
			total += gap
		}
		total += tabChildMainSize(child, zoom, vertical)
	}
	return total
}

func (b *builder) measureTabsOverflow(final bool) {
	b.measureTabsOverflowRange(0, final)
}

func (b *builder) measureTabsOverflowRange(start int, final bool) {
	if b.tabsBuild == nil {
		return
	}
	measures := b.tabsBuild.measures
	for i := start; i < len(measures); i++ {
		b.measureOneTabsOverflow(&measures[i], final)
	}
}

func (b *builder) measureOneTabsOverflow(task *tabsMeasureTask, final bool) {
	_ = final
	bar := task.bar
	if bar == nil || bar.isHidden() || task.wrapper == nil {
		return
	}
	zoom := bar.zoom
	if zoom <= 0 {
		zoom = 1
	}
	ts := ensureTabsState(b.w.state(task.fullID))
	if ts.relayoutGen != b.w.gen {
		ts.relayoutGen = b.w.gen
		ts.relayoutCount = 0
	}
	avail := task.wrapper.contentBox().Width / zoom
	if task.vertical {
		avail = task.wrapper.contentBox().Height / zoom
	}
	if task.mode == TabOverflowScrollMenu {
		want := tabsContentMainSize(bar, task.vertical) > avail+0.5
		if want != ts.overflowing && ts.relayoutCount < 2 {
			ts.overflowing = want
			ts.fitSig = task.sig
			ts.lastAvail = avail
			ts.relayoutCount++
			b.relayout = true
		}
		return
	}
	if ts.overflowCount > 0 {
		changed := task.sig != ts.fitSig || absDiff(avail, ts.lastAvail) > 0.5
		if changed && ts.relayoutCount < 2 {
			ts.overflowCount = 0
			ts.fitSig = task.sig
			ts.lastAvail = avail
			ts.relayoutCount++
			b.relayout = true
		}
		return
	}
	wantCount := b.fitTabsOverflowCount(task, avail)
	ts.fitSig = task.sig
	ts.lastAvail = avail
	if wantCount > 0 && ts.relayoutCount < 2 {
		ts.overflowCount = wantCount
		ts.relayoutCount++
		b.relayout = true
	}
}

func (b *builder) fitTabsOverflowCount(task *tabsMeasureTask, avail float32) int {
	bar := task.bar
	tabs := bar.children
	if len(tabs) == 0 || len(tabs) != len(task.pinned) {
		return 0
	}
	zoom := bar.zoom
	if zoom <= 0 {
		zoom = 1
	}
	if tabsContentMainSize(bar, task.vertical) <= avail+0.5 {
		return 0
	}
	gap := bar.style.gapX
	l, top, r, bot := bar.contentInsets()
	padMain := l + r
	if task.vertical {
		gap = bar.style.gapY
		padMain = top + bot
	}
	btnSize := max(b.th.ControlHeight, 16+resolveThemeFontSize(b.th)*b.effectiveTextScale())
	if task.vertical {
		btnSize = b.th.ControlHeight
	}
	budget := max(0, avail-btnSize-padMain)
	used := float32(0)
	priority := 0
	for i, child := range tabs {
		if !task.pinned[i] && !child.selected {
			continue
		}
		if priority > 0 {
			used += gap
		}
		used += tabChildMainSize(child, zoom, task.vertical)
		priority++
	}
	normalCount, keptNormal := 0, 0
	for i, child := range tabs {
		if task.pinned[i] || child.selected {
			continue
		}
		normalCount++
		if keptNormal < normalCount-1 {
			continue
		}
		need := tabChildMainSize(child, zoom, task.vertical)
		if priority+keptNormal > 0 {
			need += gap
		}
		if used+need <= budget+0.5 {
			used += need
			keptNormal++
		}
	}
	return normalCount - keptNormal
}

func (t tabItem) disabled() bool { return t.custom != nil && t.custom.disabled }

func (t tabItem) pinned() bool { return t.custom != nil && t.custom.pinned }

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
	if b.tabsBuild == nil || len(b.tabsBuild.reveals) == 0 {
		return
	}
	reveals := b.tabsBuild.reveals
	for _, r := range reveals {
		b.revealTab(r.bar, r.selected)
	}
	clear(reveals)
	b.tabsBuild.reveals = reveals[:0]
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
func (w *windowRuntime) commitTabClose(prev, f *frame, r tabCloseRecord) {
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
		w.endHostComposition(w.focus)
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
	w.endHostComposition(w.focus)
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
