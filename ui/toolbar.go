package ui

import (
	"fmt"
	"slices"

	"github.com/linuxsong/ambi/internal/layout"
)

// RoleToolbar is the semantic role of an action toolbar (see Toolbar).
const RoleToolbar Role = "toolbar"

// ToolbarOverflowMode controls how Toolbar handles items that exceed main-axis space.
type ToolbarOverflowMode uint8

const (
	ToolbarOverflowMenu ToolbarOverflowMode = iota // collapse overflowing items into a trailing menu (default)
	ToolbarOverflowNone                            // do not move items into an overflow menu
)

// ToolbarPriority controls the order in which items overflow when space is tight.
// Lower-priority items move to the overflow menu before higher-priority ones.
type ToolbarPriority int

const (
	ToolbarPriorityLow     ToolbarPriority = -100
	ToolbarPriorityDefault ToolbarPriority = 0
	ToolbarPriorityHigh    ToolbarPriority = 100
	ToolbarPriorityAlways  ToolbarPriority = 1 << 30 // never overflows into the menu
)

// ToolbarItemElement wraps a Toolbar child to declare overflow priority,
// pinning, or custom overflow MenuItem entries. Create it with ToolbarItem().
type ToolbarItemElement struct {
	child    Element
	priority ToolbarPriority
	pinned   bool
	overflow []MenuItem
}

func (*ToolbarItemElement) isElement() {}

// ToolbarItem wraps child so a Toolbar can assign its overflow priority,
// pin it to the primary bar, or provide custom overflow MenuItem entries.
func ToolbarItem(child Element) *ToolbarItemElement {
	if child == nil || isNilElement(child) {
		child = nil
	}
	return &ToolbarItemElement{child: child}
}

// Priority sets the item's overflow priority (higher stays on the bar longer).
func (i *ToolbarItemElement) Priority(p ToolbarPriority) *ToolbarItemElement {
	i.priority = p
	return i
}

// Pin keeps the item on the primary bar (equivalent to ToolbarPriorityAlways).
func (i *ToolbarItemElement) Pin() *ToolbarItemElement {
	i.pinned = true
	return i
}

// Overflow appends the MenuItem entries shown in the overflow menu when the
// wrapped item moves off the primary bar.
func (i *ToolbarItemElement) Overflow(items ...MenuItem) *ToolbarItemElement {
	i.overflow = append(i.overflow, items...)
	return i
}

type toolbarContext uint8

const (
	toolbarNone toolbarContext = iota
	toolbarHorizontal
	toolbarVertical
)

// ToolbarElement is an interactive action bar with roving keyboard focus,
// optional vertical orientation, and automatic overflow into a menu.
// Create it with Toolbar().
type ToolbarElement struct {
	div           DivElement
	overflowMode  ToolbarOverflowMode
	overflowItems []MenuItem
}

func (*ToolbarElement) isElement() {}

func (t *ToolbarElement) baseRef() *base       { return &t.div.base }
func (t *ToolbarElement) styleRef() *Style     { return &t.div.style }
func (t *ToolbarElement) states() *stateStyles { return &t.div.st }
func (t *ToolbarElement) markPrivate()         { t.div.markPrivate() }
func (t *ToolbarElement) setRef(r *Ref)        { t.div.setRef(r) }

// Toolbar returns a horizontal action bar with RoleToolbar, centered items, and
// a 4 px gap. Button elements inside a toolbar default to a subtle borderless
// appearance (see ButtonElement.Subtle); keyboard navigation uses a single Tab
// stop and arrow keys / Home / End within the bar.
func Toolbar(id string) *ToolbarElement {
	t := &ToolbarElement{}
	t.div.id = id
	t.div.role = RoleToolbar
	return t
}

// Horizontal lays the toolbar out horizontally (the default).
func (t *ToolbarElement) Horizontal() *ToolbarElement {
	return t.Row()
}

// Vertical lays the toolbar out vertically and switches arrow-key navigation
// and Divider orientation to match.
func (t *ToolbarElement) Vertical() *ToolbarElement {
	return t.Column()
}

// Label sets the semantic label of the toolbar.
func (t *ToolbarElement) Label(label string) *ToolbarElement {
	t.div.Label(label)
	return t
}

// Disabled makes the toolbar and all controls inside it non-interactive.
func (t *ToolbarElement) Disabled(disabled bool) *ToolbarElement {
	t.div.Disabled(disabled)
	return t
}

// Child appends children; nil (and typed-nil) elements are skipped.
func (t *ToolbarElement) Child(children ...Element) *ToolbarElement {
	t.div.Child(children...)
	return t
}

// OverflowMode sets how overflowing items are handled (default ToolbarOverflowMenu).
func (t *ToolbarElement) OverflowMode(mode ToolbarOverflowMode) *ToolbarElement {
	t.overflowMode = mode
	return t
}

// OverflowItems appends secondary menu items placed in the trailing overflow
// menu ("More options").
func (t *ToolbarElement) OverflowItems(items ...MenuItem) *ToolbarElement {
	t.overflowItems = append(t.overflowItems, items...)
	return t
}

type toolbarWarnCollector struct {
	buf   [4]toolbarWarnEntry
	extra []toolbarWarnEntry
}

func (c *toolbarWarnCollector) add(kind toolbarWarnKind, item, msg string) {
	e := toolbarWarnEntry{kind: kind, item: item, msg: msg}
	for i := range c.buf {
		if c.buf[i].kind == 0 {
			c.buf[i] = e
			return
		}
	}
	c.extra = append(c.extra, e)
}

func (c *toolbarWarnCollector) flush(b *builder, tb *node) {
	var slot *nodeSlot
	emit := func(e toolbarWarnEntry) {
		if e.kind == 0 {
			return
		}
		if slot == nil {
			slot = b.slotOf(tb)
		}
		e.slot = slot
		b.w.pendingToolbarWarn = append(b.w.pendingToolbarWarn, e)
	}
	for i := range c.buf {
		emit(c.buf[i])
	}
	for i := range c.extra {
		emit(c.extra[i])
	}
}

func (t *ToolbarElement) buildToolbar(b *builder, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	d := t.div
	d.defaults = (&Style{}).Row().AlignItems(Center).Gap(4)
	// Resolve state styles once, before choosing the context for children.
	id := d.id
	if id != "" {
		id = joinID(scope, id)
	}
	res := b.resolveContainerStyle(&d, parent, id, disabled || d.disabled, true)
	tb := toolbarHorizontal
	if res.style.direction == dirColumn || res.style.direction == dirColumnReverse {
		tb = toolbarVertical
		d.ownAttrs().orientation = semanticOrientationVertical
	} else {
		d.ownAttrs().orientation = semanticOrientationHorizontal
	}

	var warns toolbarWarnCollector
	hasDynamic := d.id != "" && t.overflowMode == ToolbarOverflowMenu
	var meta *toolbarMeta
	var staticOverflow []MenuItem
	if !hasDynamic {
		if d.id == "" {
			b.noViewReuse()
			if !b.w.verifying() {
				warns.add(tbWarnEmptyID, "", "ui: Toolbar requires a non-empty ID")
			}
		}
		if len(t.overflowItems) > 0 {
			staticOverflow = t.overflowItems
		}
	} else {
		meta = &toolbarMeta{
			disabled:       disabled || d.disabled,
			alwaysShowMore: len(t.overflowItems) > 0,
			moreLabel:      b.appStrings().MoreOptions,
			items:          make([]toolbarItemMeta, 0, len(d.children)),
		}
		if len(t.overflowItems) > 0 {
			meta.staticOverflow = slices.Clone(t.overflowItems)
		}
	}

	prevCtx := b.ctx
	prevNoShrink := b.toolbarNoShrink
	prevPendingMeta := b.pendingToolbarMeta
	prevPendingStatic := b.pendingToolbarStaticOverflow
	prevPendingOpenMS := b.pendingToolbarOpenMS
	prevWarns := b.toolbarWarns

	b.ctx = b.withToolbar(tb)
	b.toolbarNoShrink = false
	b.pendingToolbarMeta = meta
	b.pendingToolbarStaticOverflow = staticOverflow
	b.pendingToolbarOpenMS = nil
	if hasDynamic && !b.w.verifying() {
		b.toolbarWarns = &warns
	} else {
		b.toolbarWarns = nil
	}
	n := b.buildContainer(&d, parent, owner, scope, ts, disabled, false, &res)
	openMS := b.pendingToolbarOpenMS

	b.ctx = prevCtx
	b.toolbarNoShrink = prevNoShrink
	b.pendingToolbarMeta = prevPendingMeta
	b.pendingToolbarStaticOverflow = prevPendingStatic
	b.pendingToolbarOpenMS = prevPendingOpenMS
	b.toolbarWarns = prevWarns

	if n != nil {
		if hasDynamic {
			b.toolbars = append(b.toolbars, builtToolbar{
				meta:   meta,
				tbNode: n,
				openMS: openMS,
			})
			b.recordToolbarMeta(meta)
		}
		warns.flush(b, n)
	}
	return n
}

func (b *builder) buildToolbarItemNode(el Element, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	if wrap, ok := el.(*ToolbarItemElement); ok {
		ch := wrap.child
		unwrapped := false
		for {
			tsEl, ok := ch.(*themeScopeEl)
			if !ok || tsEl.theme != nil {
				break
			}
			if !unwrapped {
				prevLG, prevLI := b.enterLocalCallback()
				defer b.restoreLocalCallback(prevLG, prevLI)
				if !b.w.verifying() && b.localCallbackGen != 0 {
					prevEncOut := b.pushOutput(b.localCallbackGen)
					defer b.restoreOutput(prevEncOut)
				}
			}
			ch = b.evalThemeScope(tsEl, owner, scope, ts.layoutDirection, b.th)
			unwrapped = true
		}
		if unwrapped {
			wrapCopy := *wrap
			wrapCopy.child = ch
			el = &wrapCopy
		}
	}
	child, spec, wrapSpec, needsNoShrink := parseToolbarItemSpec(el)
	if child == nil {
		return nil
	}

	prevNoShrink := b.toolbarNoShrink
	prevInItem := b.inToolbarItem
	if needsNoShrink {
		b.toolbarNoShrink = true
	}
	b.inToolbarItem = true

	var outerView *viewBuildCache
	viewsBefore := 0
	isFERow := false
	if n := len(b.viewBuilds); n > 0 {
		outerView = b.viewBuilds[n-1]
		viewsBefore = len(outerView.views)
		_, isFERow = outerView.component.(*forEachRowComp)
	}

	cn := b.build(child, parent, owner, scope, ts, disabled)

	b.toolbarNoShrink = prevNoShrink
	b.inToolbarItem = prevInItem

	if cn == nil {
		return nil
	}

	spec.build = cn.nodeBuild
	spec.slot = cn.slot
	if spec.key == "" && cn.id != "" {
		spec.key = cn.id
	}
	b.applyToolbarItemLayout(cn, &spec)

	if spec.unprojectable {
		key := spec.key
		if key == "" {
			if b.activeToolbar != nil && parent == b.activeToolbar.tbNode {
				key = fmt.Sprintf("#%d", len(b.activeToolbar.items))
			} else {
				key = fmt.Sprintf("#%d", len(parent.children))
			}
		}
		msg := fmt.Sprintf("ui: Toolbar %q ToolbarItem %s needs Overflow(...), Pin(), or Button", parent.id, key)
		if b.toolbarWarns != nil {
			b.toolbarWarns.add(tbWarnUnprojectableItem, key, msg)
		} else if !b.w.verifying() {
			b.w.pendingToolbarWarn = append(b.w.pendingToolbarWarn, toolbarWarnEntry{
				slot: b.slotOf(parent),
				kind: tbWarnUnprojectableItem,
				item: key,
				msg:  msg,
			})
		}
	}

	if b.activeToolbar != nil && parent == b.activeToolbar.tbNode {
		b.activeToolbar.items = append(b.activeToolbar.items, spec)
		if wrapSpec != nil && outerView != nil && len(outerView.views) > viewsBefore {
			for _, childCache := range outerView.views[viewsBefore:] {
				if childCache != nil && childCache.root == cn {
					childCache.toolbarWrapper = wrapSpec
					specCopy := spec
					childCache.toolbarItem = &specCopy
					break
				}
			}
		}
	}
	if isFERow {
		specCopy := spec
		outerView.toolbarItem = &specCopy
	}
	return cn
}

func (b *builder) appendToolbarOverflowButton(tbNode *node, owner View, scope string, ts textStyle, disabled bool, moreLabel string) {
	btnEl := Button("overflow", "").Icon(IconMore).Label(moreLabel)
	d := btnEl.lowerButton(b.th, true)

	prevInItem := b.inToolbarItem
	b.inToolbarItem = true
	b.pendingToolbarOverflowMore = true
	moreNode := b.buildContainerWrapped(d, tbNode, owner, scope, ts, disabled, false, 0)
	b.pendingToolbarOverflowMore = false
	b.inToolbarItem = prevInItem
	if moreNode == nil {
		return
	}

	b.pendingToolbarOpenMS = b.wireToolbarOverflowTrigger(moreNode)
	if b.pendingToolbarOpenMS != nil && b.pendingToolbarOpenMS.open {
		// Reserve declaration order in b.layers so post-layout projection
		// preserves paint, hit-testing, and Escape dismissal sequence.
		b.deferFrameworkLayer(deferredLayer{anchor: moreNode})
	}
	b.tree.SetToolbarItem(moreNode.lid, layout.ToolbarItemOverflow, 0)
	tbNode.children = append(tbNode.children, moreNode)
}

func (b *builder) appendStaticToolbarOverflowButton(tbNode *node, owner View, scope string, ts textStyle, disabled bool, items []MenuItem) {
	btnEl := Button("overflow", "").Icon(IconMore).Label(b.appStrings().MoreOptions).Menu(items...)
	b.pendingToolbarOverflowMore = true
	moreNode := b.build(btnEl, tbNode, owner, scope, ts, disabled)
	b.pendingToolbarOverflowMore = false
	if moreNode != nil {
		tbNode.children = append(tbNode.children, moreNode)
	}
}

func (b *builder) wireToolbarOverflowTrigger(n *node) *menuState {
	if n.id == "" {
		return nil
	}
	fullID := n.id
	st := b.readState(fullID, stateOpen)
	isOpen := st.open && st.menu != nil && st.menu.open
	var openMS *menuState
	if isOpen {
		b.noViewReuse()
		openMS = st.menu
	}
	n.menuOpener = menuOpenerButton
	n.selectRow = true
	n.expanded = 1
	if isOpen {
		n.expanded = 2
	}
	menuID := joinID(fullID, "menu")
	n.onClick = func(cx *Cx) {
		cur := cx.w.state(fullID)
		if cur.open && cur.menu != nil && cur.menu.open {
			cx.w.closeMenu(cur.menu, menuID)
			return
		}
		cx.w.openToolbarOverflowMenu(fullID, false, 0)
	}
	verticalToolbar := b.toolbarContext() == toolbarVertical
	n.onKeyDown = func(cx *Cx, e KeyEvent) bool {
		cur := cx.w.states[fullID]
		if (cur != nil && cur.open && cur.menu != nil && cur.menu.open) || e.Mods != 0 {
			return false
		}
		switch e.Key {
		case "down":
			if verticalToolbar {
				return false
			}
			cx.w.openToolbarOverflowMenu(fullID, true, 0)
		case "enter", "space":
			cx.w.openToolbarOverflowMenu(fullID, true, 0)
		case "up":
			if verticalToolbar {
				return false
			}
			cx.w.openToolbarOverflowMenu(fullID, true, 2)
		default:
			return false
		}
		return true
	}
	return openMS
}
