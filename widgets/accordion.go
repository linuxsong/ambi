package widgets

import (
	"slices"

	"github.com/linuxsong/ambi/core"
)

// AccordionItemElement configures a single section inside an Accordion.
type AccordionItemElement struct {
	key      string
	title    string
	content  core.Element
	icon     core.Element
	trailing core.Element
	disabled bool
	label    string
	hasLabel bool
	id       string
}

type accordionItemProps struct {
	key         string
	title       string
	content     core.Element
	hasContent  bool
	icon        core.Element
	hasIcon     bool
	trailing    core.Element
	hasTrailing bool
	disabled    bool
	label       string
	hasLabel    bool
	id          string
}

// AccordionItem returns a builder for a single accordion section identified by
// its unique logical key, displaying title and optional content.
func AccordionItem(key, title string, content core.Element) *AccordionItemElement {
	return &AccordionItemElement{
		key:     key,
		title:   title,
		content: content,
	}
}

// Icon sets an optional decorative leading icon slot inside the item header button.
func (item *AccordionItemElement) Icon(el core.Element) *AccordionItemElement {
	if item == nil {
		return nil
	}
	item.icon = el
	return item
}

// Trailing sets an optional trailing element placed outside the RoleHeading
// wrapper as a sibling in the header row (per WAI-ARIA APG).
func (item *AccordionItemElement) Trailing(el core.Element) *AccordionItemElement {
	if item == nil {
		return nil
	}
	item.trailing = el
	return item
}

// Disabled disables only this item's header trigger button; expanded panel
// content and Trailing remain interactive unless disabled themselves or by an
// ancestor container.
func (item *AccordionItemElement) Disabled(disabled bool) *AccordionItemElement {
	if item == nil {
		return nil
	}
	item.disabled = disabled
	return item
}

// Label sets an explicit accessible label on this item's heading and header
// button. Passing "" suppresses the title fallback.
func (item *AccordionItemElement) Label(label string) *AccordionItemElement {
	if item == nil {
		return nil
	}
	item.label = label
	item.hasLabel = true
	return item
}

// ID sets an explicit external node ID on this item's wrapper node only.
// It never overrides or alters the descendant scope segment (owned solely by item.key).
func (item *AccordionItemElement) ID(id string) *AccordionItemElement {
	if item == nil {
		return nil
	}
	item.id = id
	return item
}

func (item *AccordionItemElement) freeze() accordionItemProps {
	content, hasContent := core.SingleSlot(item.content)
	icon, hasIcon := core.SingleSlot(item.icon)
	trailing, hasTrailing := core.SingleSlot(item.trailing)
	return accordionItemProps{
		key:         item.key,
		title:       item.title,
		content:     content,
		hasContent:  hasContent,
		icon:        icon,
		hasIcon:     hasIcon,
		trailing:    trailing,
		hasTrailing: hasTrailing,
		disabled:    item.disabled,
		label:       item.label,
		hasLabel:    item.hasLabel,
		id:          item.id,
	}
}

// AccordionElement configures a controlled, WAI-ARIA APG-compliant accordion
// consisting of collapsible sections with independent Tab stops and arrow-key
// header navigation.
type AccordionElement struct {
	common          commonConfig
	items           []accordionItemProps
	expanded        []string
	onChange        func(cx *core.Cx, keys []string)
	multiple        bool
	collapsible     bool
	keepMounted     bool
	headingLevel    int
	hasHeadingLevel bool
	panelRegion     bool
	hasPanelRegion  bool
	disabled        bool
	label           string
}

type accordionProps struct {
	common         commonConfig
	items          []accordionItemProps
	expanded       []string
	onChange       func(cx *core.Cx, keys []string)
	multiple       bool
	collapsible    bool
	keepMounted    bool
	headingLevel   int
	panelRegion    bool
	hasPanelRegion bool
	disabled       bool
	label          string
}

// Accordion returns an accordion builder populated with items in order,
// skipping nil entries and freezing each item's snapshot immediately on insertion.
func Accordion(items ...*AccordionItemElement) *AccordionElement {
	e := &AccordionElement{collapsible: true}
	return e.Items(items...)
}

// Item appends a single accordion item, skipping nil and freezing its snapshot immediately.
func (e *AccordionElement) Item(item *AccordionItemElement) *AccordionElement {
	if e == nil {
		return nil
	}
	if item != nil {
		e.items = append(e.items, item.freeze())
	}
	return e
}

// Items appends accordion items in order, skipping nil entries and freezing each immediately.
func (e *AccordionElement) Items(items ...*AccordionItemElement) *AccordionElement {
	if e == nil {
		return nil
	}
	for _, item := range items {
		if item != nil {
			e.items = append(e.items, item.freeze())
		}
	}
	return e
}

// Expanded replaces the controlled set of expanded item keys.
func (e *AccordionElement) Expanded(keys ...string) *AccordionElement {
	if e == nil {
		return nil
	}
	e.expanded = slices.Clone(keys)
	return e
}

// OnChange registers a callback invoked with the requested expanded key slice
// in document order when a header button is activated.
func (e *AccordionElement) OnChange(fn func(cx *core.Cx, keys []string)) *AccordionElement {
	if e == nil {
		return nil
	}
	e.onChange = fn
	return e
}

// Multiple enables or disables opening multiple sections simultaneously.
func (e *AccordionElement) Multiple(multiple bool) *AccordionElement {
	if e == nil {
		return nil
	}
	e.multiple = multiple
	return e
}

// Collapsible controls whether the last remaining open section may be collapsed.
func (e *AccordionElement) Collapsible(collapsible bool) *AccordionElement {
	if e == nil {
		return nil
	}
	e.collapsible = collapsible
	return e
}

// KeepMounted keeps collapsed panels mounted and hidden via Style.Hidden(true)
// so descendant component state is preserved across collapses.
func (e *AccordionElement) KeepMounted(keep bool) *AccordionElement {
	if e == nil {
		return nil
	}
	e.keepMounted = keep
	return e
}

// HeadingLevel configures the WAI-ARIA heading level (1..6, default 3).
// Calls are last-wins; an out-of-range final value fails during rendering via
// core.Fail(ErrAccordionInvalidHeadingLevel).
func (e *AccordionElement) HeadingLevel(level int) *AccordionElement {
	if e == nil {
		return nil
	}
	e.headingLevel = level
	e.hasHeadingLevel = true
	return e
}

// PanelRegion overrides whether expanded panels emit RoleRegion landmarks.
// By default, panels emit RoleRegion when the accordion has 6 or fewer items.
func (e *AccordionElement) PanelRegion(region bool) *AccordionElement {
	if e == nil {
		return nil
	}
	e.panelRegion = region
	e.hasPanelRegion = true
	return e
}

// Disabled disables all item header trigger buttons and container arrow-key
// header navigation without physically disabling expanded panel contents or
// Trailing elements.
func (e *AccordionElement) Disabled(disabled bool) *AccordionElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// Label sets an optional accessible group label on the accordion root. When
// non-empty, the root emits RoleGroup with label.
func (e *AccordionElement) Label(label string) *AccordionElement {
	if e == nil {
		return nil
	}
	e.label = label
	return e
}

// Style appends custom styles onto the accordion root.
func (e *AccordionElement) Style(styles ...core.Style) *AccordionElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the accordion root.
func (e *AccordionElement) Paint(b core.PaintBindings) *AccordionElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the accordion root node.
func (e *AccordionElement) Ref(r *core.Ref) *AccordionElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the accordion root as privacy-sensitive.
func (e *AccordionElement) Private() *AccordionElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the accordion root and establishes
// the descendant path namespace for its items.
func (e *AccordionElement) ID(id string) *AccordionElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the accordion shell.
func (e *AccordionElement) ScopeID(scope string) *AccordionElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the accordion shell.
func (e *AccordionElement) Key(key string) *AccordionElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the accordion shell.
func (e *AccordionElement) GlobalKey(key core.GlobalKey) *AccordionElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

func accordionItemIndexByKey(items []accordionItemProps, key string) int {
	for i := range items {
		if items[i].key == key {
			return i
		}
	}
	return -1
}

func resolveAccordionOpenSet(items []accordionItemProps, expanded []string, multiple bool) ([]bool, int) {
	openMask := make([]bool, len(items))
	if !multiple {
		firstIdx := len(items)
		for _, key := range expanded {
			if idx := accordionItemIndexByKey(items, key); idx >= 0 && idx < firstIdx {
				firstIdx = idx
			}
		}
		if firstIdx < len(items) {
			openMask[firstIdx] = true
			return openMask, 1
		}
		return openMask, 0
	}
	openCount := 0
	for _, key := range expanded {
		if idx := accordionItemIndexByKey(items, key); idx >= 0 && !openMask[idx] {
			openMask[idx] = true
			openCount++
		}
	}
	return openMask, openCount
}

func computeAccordionNextKeys(
	items []accordionItemProps,
	openMask []bool,
	openCount int,
	targetIdx int,
	multiple bool,
	collapsible bool,
) ([]string, bool) {
	if openMask[targetIdx] && !collapsible && openCount <= 1 {
		return nil, false
	}
	if !multiple {
		if openMask[targetIdx] {
			return nil, true
		}
		return []string{items[targetIdx].key}, true
	}
	var next []string
	for i := range items {
		wantOpen := openMask[i]
		if i == targetIdx {
			wantOpen = !wantOpen
		}
		if wantOpen {
			next = append(next, items[i].key)
		}
	}
	return next, true
}

func accordionNextHeaderIndex(enabled []int, pos int, key core.KeyName) int {
	switch key {
	case core.KeyDown:
		return enabled[(pos+1)%len(enabled)]
	case core.KeyUp:
		return enabled[(pos-1+len(enabled))%len(enabled)]
	case core.KeyHome:
		return enabled[0]
	default: // core.KeyEnd
		return enabled[len(enabled)-1]
	}
}

func applyAccordionItemLabel(sem *core.SemanticsBuilder, item *accordionItemProps) {
	if item.hasLabel {
		sem.Label(item.label)
	} else if item.title != "" {
		sem.Label(item.title)
	}
}

func buildAccordionHeaderStyle(th *core.Theme, m controlMetrics, nonInteractive bool) core.Style {
	sb := core.NewStyle().
		Row().AlignItems(core.Center).Gap(m.gap).
		MinHeight(m.minHeight).PaddingX(m.subtlePadX).
		Radius(m.radius).TextColor(core.ColorText).
		Grow(1).Shrink(1).MinWidth(0).
		FocusRing(core.FocusRingAuto).Transition(th.DurationFast)
	if nonInteractive {
		sb.Cursor(core.CursorDefault)
	} else {
		sb.Cursor(core.CursorPointer).
			HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
			ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) })
	}
	sb.DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.5).Cursor(core.CursorDefault) })
	return sb.Build()
}

func buildAccordionItemPanel(
	th *core.Theme,
	item *accordionItemProps,
	itemSeg string,
	open bool,
	keepMounted bool,
	showRegion bool,
	headerRef *core.Ref,
) core.Element {
	if !item.hasContent || (!open && !keepMounted) {
		return nil
	}
	panelChild := item.content
	if itemSeg != "" {
		panelChild = core.WithScopeID("panel", panelChild)
	}
	var panelStyle core.Style
	if keepMounted {
		panelStyle = core.NewStyle().Column().Hidden(!open).Build()
	} else {
		panelStyle = buildFadePanelStyle(th)
	}
	panelDiv := core.Div(panelChild).Style(panelStyle)
	if itemSeg != "" {
		panelDiv.ID("panel")
	}
	var panelEl core.Element = panelDiv
	if showRegion {
		panelSem := core.NewSemantics().Role(core.RoleRegion).LabelledBy(headerRef).Build()
		panelEl = core.WithSemantics(panelSem, panelDiv)
	}
	if itemSeg != "" {
		panelEl = core.WithScopeID(itemSeg, panelEl)
	}
	return panelEl
}

type accordionComp struct {
	props      core.ReadSource[accordionProps]
	headerRefs map[string]*core.Ref
}

func newAccordionComp(ic *core.InitContext, props core.ReadSource[accordionProps]) *accordionComp {
	c := &accordionComp{
		props:      props,
		headerRefs: make(map[string]*core.Ref),
	}
	core.Effect(ic, func(cx *core.Cx) func() {
		p := c.props.Get(cx)
		c.pruneHeaderRefs(p.items)
		return nil
	})
	return c
}

func (c *accordionComp) headerRefFor(cx *core.Cx, key string) *core.Ref {
	if ref := c.headerRefs[key]; ref != nil {
		return ref
	}
	if core.IsVerifyReadOnly(cx) {
		return nil
	}
	ref := core.NewRef()
	c.headerRefs[key] = ref
	return ref
}

func (c *accordionComp) pruneHeaderRefs(items []accordionItemProps) {
	if len(c.headerRefs) == 0 {
		return
	}
	keep := make(map[string]struct{}, len(items))
	for i := range items {
		keep[items[i].key] = struct{}{}
	}
	for k := range c.headerRefs {
		if _, ok := keep[k]; !ok {
			delete(c.headerRefs, k)
		}
	}
}

func (c *accordionComp) toggleItem(cx *core.Cx, key string) {
	p := c.props.Peek()
	if p.disabled || p.onChange == nil {
		// D3612-EXEMPT-DEFENSIVE: guards against stale click callbacks after props disable or clear OnChange.
		return
	}
	idx := accordionItemIndexByKey(p.items, key)
	if idx < 0 || p.items[idx].disabled {
		// D3612-EXEMPT-DEFENSIVE: guards against stale click callbacks after item removal or disablement.
		return
	}
	openMask, openCount := resolveAccordionOpenSet(p.items, p.expanded, p.multiple)
	nextKeys, changed := computeAccordionNextKeys(p.items, openMask, openCount, idx, p.multiple, p.collapsible)
	if !changed {
		// D3612-EXEMPT-DEFENSIVE: guards against stale click callbacks when item became locked-open.
		return
	}
	p.onChange(cx, nextKeys)
}

func (c *accordionComp) handleKeyDown(cx *core.Cx, ev core.KeyEvent) bool {
	if ev.Modifiers != core.ModifierNone {
		return false
	}
	switch ev.Key {
	case core.KeyDown, core.KeyUp, core.KeyHome, core.KeyEnd:
	default:
		return false
	}
	p := c.props.Peek()
	if p.disabled {
		return false
	}
	curID := cx.FocusedNode()
	if !curID.Valid() {
		// D3612-EXEMPT-DEFENSIVE: prevents zero NodeID(0) from matching an unmounted Ref.
		return false
	}
	var enabled []int
	curPos := -1
	for i := range p.items {
		if p.items[i].disabled {
			continue
		}
		if ref := c.headerRefs[p.items[i].key]; ref != nil && ref.NodeID() == curID {
			curPos = len(enabled)
		}
		enabled = append(enabled, i)
	}
	if curPos < 0 {
		return false
	}
	curIdx := enabled[curPos]
	targetIdx := accordionNextHeaderIndex(enabled, curPos, ev.Key)
	if targetIdx != curIdx {
		if ref := c.headerRefs[p.items[targetIdx].key]; ref != nil && ref.NodeID().Valid() {
			ref.Focus(cx)
		}
	}
	return true
}

func (c *accordionComp) buildItemHeader(
	th *core.Theme,
	m controlMetrics,
	p *accordionProps,
	item *accordionItemProps,
	itemSeg string,
	open bool,
	lockedOpen bool,
	headerRef *core.Ref,
) core.Element {
	physDisabled := p.disabled || item.disabled

	chevronSize := max(float32(10), m.fontSize-2)
	chevron := chevronForwardCanvas(chevronSize)
	if open {
		chevron = menuChevronDownCanvas(chevronSize)
	}
	chevronWrap := core.Div(chevron).Style(
		core.NewStyle().Row().AlignItems(core.Center).TextColor(core.ColorTextMuted).Shrink(0).Build(),
	)

	btnChildren := make([]core.Element, 0, 3)
	btnChildren = append(btnChildren, chevronWrap)
	if item.hasIcon {
		btnChildren = append(btnChildren, buildDecorativeIcon(item.icon))
	}
	btnChildren = append(btnChildren, core.Text(item.title).Style(headerTitleTruncateStyle))

	headerBtn := core.Div(btnChildren...).
		Ref(headerRef).
		Disabled(physDisabled).
		Focusable(!physDisabled).
		Style(buildAccordionHeaderStyle(th, m, physDisabled || lockedOpen))
	if itemSeg != "" {
		headerBtn.ID("header")
	}

	btnSem := core.NewSemantics().
		Role(core.RoleButton).
		Expanded(open).
		PresentationalDescendants(true)
	applyAccordionItemLabel(btnSem, item)

	if lockedOpen && !physDisabled {
		headerBtn.BlockActivation(true)
		btnSem.Disabled(true)
	} else if !physDisabled && p.onChange != nil {
		itemKey := item.key
		headerBtn.OnClick(func(ecx *core.Cx) {
			c.toggleItem(ecx, itemKey)
		})
	}

	headingDiv := core.Div(core.WithSemantics(btnSem.Build(), headerBtn)).Style(
		core.NewStyle().Row().Grow(1).Shrink(1).MinWidth(0).Build(),
	)
	headingSem := core.NewSemantics().
		Role(core.RoleHeading).
		HeadingLevel(p.headingLevel)
	applyAccordionItemLabel(headingSem, item)

	rowChildren := make([]core.Element, 1, 2)
	rowChildren[0] = core.WithSemantics(headingSem.Build(), headingDiv)
	if item.hasTrailing {
		trailingWrap := core.Div(item.trailing).Style(
			core.NewStyle().Row().AlignItems(core.Center).Shrink(0).Build(),
		)
		rowChildren = append(rowChildren, trailingWrap)
	}

	headerRow := core.Div(rowChildren...).Style(
		core.NewStyle().Row().AlignItems(core.Center).Gap(m.gap).Build(),
	)
	if itemSeg != "" {
		return core.WithScopeID(itemSeg, headerRow)
	}
	return headerRow
}

func (c *accordionComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	th := cx.Theme()
	m := resolveControlMetrics(th, cx.ControlSize(), cx.TextScale())
	accID := p.common.ident.id

	openMask, openCount := resolveAccordionOpenSet(p.items, p.expanded, p.multiple)
	showRegion := p.panelRegion
	if !p.hasPanelRegion {
		showRegion = len(p.items) <= 6
	}

	itemStyle := core.NewStyle().Column().BorderBottomWidth(1).BorderColor(core.ColorBorder).Build()
	itemEls := make([]core.Element, 0, len(p.items))
	for i := range p.items {
		item := &p.items[i]
		open := openMask[i]
		lockedOpen := false
		if open && !p.collapsible {
			_, canToggle := computeAccordionNextKeys(p.items, openMask, openCount, i, p.multiple, p.collapsible)
			lockedOpen = !canToggle
		}
		itemSeg := ""
		if accID != "" && item.key != "" {
			itemSeg = item.key
		}
		headerRef := c.headerRefFor(cx, item.key)
		headerEl := c.buildItemHeader(th, m, &p, item, itemSeg, open, lockedOpen, headerRef)
		panelEl := buildAccordionItemPanel(th, item, itemSeg, open, p.keepMounted, showRegion, headerRef)

		itemChildren := make([]core.Element, 1, 2)
		itemChildren[0] = headerEl
		if panelEl != nil {
			itemChildren = append(itemChildren, panelEl)
		}
		itemWrap := core.Div(itemChildren...).Style(itemStyle)
		if item.id != "" {
			itemWrap.ID(item.id)
		}
		var itemEl core.Element = itemWrap
		if accID != "" {
			itemEl = core.WithScopeID(accID, itemWrap)
		}
		itemEls = append(itemEls, core.Keyed(item.key, itemEl))
	}

	rootStyle := core.NewStyle().
		Column().
		TextColor(core.ColorText).FontSize(m.fontSize).
		Build()
	root := core.Div(itemEls...).OnKeyDown(c.handleKeyDown)
	rootEl := applyRootVisual(root, rootStyle, p.common)
	if p.label != "" {
		sem := core.NewSemantics().Role(core.RoleGroup).Label(p.label).Build()
		return core.WithSemantics(sem, rootEl)
	}
	return rootEl
}

// Element freezes the Accordion builder into an immutable core.Element.
func (e *AccordionElement) Element() core.Element {
	if e == nil {
		return nil
	}
	common := e.common.freeze()
	effLevel := 3
	if e.hasHeadingLevel {
		if e.headingLevel < 1 || e.headingLevel > 6 {
			return applyShellIdentity(core.Fail(ErrAccordionInvalidHeadingLevel), common.ident)
		}
		effLevel = e.headingLevel
	}
	seen := make(map[string]struct{}, len(e.items))
	for i := range e.items {
		k := e.items[i].key
		if _, dup := seen[k]; dup {
			return applyShellIdentity(core.Fail(ErrAccordionDuplicateKey), common.ident)
		}
		seen[k] = struct{}{}
	}
	p := accordionProps{
		common:         common,
		items:          slices.Clone(e.items),
		expanded:       slices.Clone(e.expanded),
		onChange:       e.onChange,
		multiple:       e.multiple,
		collapsible:    e.collapsible,
		keepMounted:    e.keepMounted,
		headingLevel:   effLevel,
		panelRegion:    e.panelRegion,
		hasPanelRegion: e.hasPanelRegion,
		disabled:       e.disabled,
		label:          e.label,
	}
	el := core.MountWith(p, newAccordionComp)
	return applyShellIdentity(el, common.ident)
}
