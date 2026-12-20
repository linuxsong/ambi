package ui

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/layout"
)

type toolbarWarnKind uint8

const (
	tbWarnEmptyID toolbarWarnKind = iota + 1
	tbWarnEmptyButtonTitle
	tbWarnUnprojectableItem
)

type toolbarWarnEntry struct {
	slot *nodeSlot
	kind toolbarWarnKind
	item string
	msg  string
}

type toolbarItemKind uint8

const (
	tbKindButton toolbarItemKind = iota
	tbKindDivider
	tbKindSpacer
	tbKindCustom
)

type toolbarButtonMeta struct {
	id          string
	text        string
	label       string
	hasLabel    bool
	icon        IconSource
	destructive bool
	private     bool
	disabled    bool
	loading     bool
	isToggle    bool
	checked     bool
	hasSubMenu  bool
	action      ActionCall
	onClick     func(*Cx)
	onToggle    func(*Cx, bool)
	subMenu     []MenuItem
}

func (m toolbarButtonMeta) hasTitle() bool {
	return (m.hasLabel && m.label != "") || m.text != ""
}

type toolbarWrapperSpec struct {
	priority       ToolbarPriority
	pinned         bool
	customOverflow []MenuItem
}

type toolbarItemMeta struct {
	build          *nodeBuild
	slot           *nodeSlot
	kind           toolbarItemKind
	priority       ToolbarPriority
	pinned         bool
	canOverflow    bool
	unprojectable  bool
	key            string
	customOverflow []MenuItem
	btn            toolbarButtonMeta
}

// toolbarMeta stores static item metadata declared when building one dynamic-overflow
// Toolbar so layout prep and overflow menu projection can run in later reused frames.
type toolbarMeta struct {
	owner          *viewBuildCache
	tbNode         *node
	tbSlot         *nodeSlot
	moreLabel      string
	disabled       bool
	alwaysShowMore bool
	staticOverflow []MenuItem
	items          []toolbarItemMeta
}

type builtToolbar struct {
	meta   *toolbarMeta
	tbNode *node
	openMS *menuState
}

func isToolbarDivider(el Element) (*DivElement, bool) {
	d, ok := el.(*DivElement)
	return d, ok && d.preset == divPresetDivider
}

func isToolbarSpacer(el Element) bool {
	d, ok := el.(*DivElement)
	return ok && d.id == "" && d.role == RoleNone && d.preset == divPresetNone &&
		len(d.children) == 0 && d.style.grow > 0 && memoDiv(d)
}

func elementID(el Element) string {
	switch e := el.(type) {
	case *ButtonElement:
		return e.id
	case *DivElement:
		return e.id
	case *TextElement:
		return e.id
	case *CheckboxElement:
		return e.id
	case selectLowerable:
		return e.selectID()
	case *SliderElement:
		return e.id
	case *RangeSliderElement:
		return e.id
	case *TextFieldElement:
		return e.id
	case *TextAreaElement:
		return e.id
	case *SearchFieldElement:
		return e.id
	case *NumberFieldElement:
		return e.id
	case *DateFieldElement:
		return e.id
	case *TimeFieldElement:
		return e.id
	case *RangeCalendarElement:
		return e.id
	case *DateRangeFieldElement:
		return e.id
	case *SegmentedElement:
		return e.id
	case *ToolbarElement:
		return e.div.id
	case *ImageElement:
		return e.id
	case *IconElement:
		return e.id
	case *ComboboxElement:
		return e.id
	case *DisclosureElement:
		return e.id
	case *WebViewElement:
		return e.id
	}
	return ""
}

func clampToolbarPriority(p ToolbarPriority) int32 {
	const (
		minP = -1 << 31
		maxP = 1<<31 - 1
	)
	if p < minP {
		return minP
	}
	if p > maxP {
		return maxP
	}
	return int32(p)
}

func (s *toolbarItemMeta) layoutItemKind(forcePinned bool) (layout.ToolbarItemKind, int32) {
	switch s.kind {
	case tbKindDivider:
		return layout.ToolbarItemDivider, 0
	case tbKindSpacer:
		return layout.ToolbarItemSpacer, 0
	}
	if forcePinned || !s.canOverflow {
		return layout.ToolbarItemFixed, 0
	}
	return layout.ToolbarItemCollapsible, clampToolbarPriority(s.priority)
}

func snapshotButtonMeta(b *ButtonElement) toolbarButtonMeta {
	bm := toolbarButtonMeta{
		id:          b.id,
		text:        b.text,
		label:       b.label,
		hasLabel:    b.hasLabel,
		icon:        b.icon,
		destructive: b.destructive,
		private:     b.private,
		disabled:    b.disabled,
		loading:     b.loading,
		isToggle:    b.isToggle,
		checked:     b.checked,
		action:      b.action,
		onClick:     b.onClick,
		onToggle:    b.onToggle,
	}
	if ms := b.menuSpec(); ms != nil {
		bm.hasSubMenu = true
		bm.subMenu = slices.Clone(ms.button)
	}
	return bm
}

func parseToolbarItemSpec(el Element) (child Element, spec toolbarItemMeta, wrapSpec *toolbarWrapperSpec, needsNoShrink bool) {
	child = el
	var wrap *ToolbarItemElement
	if w, ok := el.(*ToolbarItemElement); ok {
		wrap = w
		child = w.child
		if child == nil {
			return nil, spec, nil, false
		}
		spec.priority = w.priority
		spec.pinned = w.pinned || w.priority >= ToolbarPriorityAlways
		spec.customOverflow = w.overflow
	}
	if b, ok := child.(*ButtonElement); ok {
		spec.kind = tbKindButton
		spec.key = b.id
		spec.canOverflow = !spec.pinned
		spec.btn = snapshotButtonMeta(b)
		return child, spec, nil, false
	}
	if _, ok := isToolbarDivider(child); ok {
		spec.kind = tbKindDivider
		return child, spec, nil, false
	}
	if isToolbarSpacer(child) {
		spec.kind = tbKindSpacer
		return child, spec, nil, false
	}
	spec.kind = tbKindCustom
	spec.key = elementID(child)
	if wrap != nil {
		needsNoShrink = true
		if !spec.pinned {
			if len(wrap.overflow) > 0 {
				spec.canOverflow = true
			} else {
				spec.unprojectable = true
			}
		}
		wrapSpec = &toolbarWrapperSpec{
			priority:       spec.priority,
			pinned:         spec.pinned,
			customOverflow: spec.customOverflow,
		}
	}
	return child, spec, wrapSpec, needsNoShrink
}

func (b *builder) applyToolbarWrapper(root *node, w *toolbarWrapperSpec) *toolbarItemMeta {
	spec := toolbarItemMeta{
		build:          root.nodeBuild,
		slot:           root.slot,
		kind:           tbKindCustom,
		priority:       w.priority,
		pinned:         w.pinned,
		key:            root.id,
		customOverflow: w.customOverflow,
	}
	if !spec.pinned {
		if len(w.customOverflow) > 0 {
			spec.canOverflow = true
		} else {
			spec.unprojectable = true
		}
	}
	b.applyToolbarItemLayout(root, &spec)
	return &spec
}

func (b *builder) applyToolbarItemLayout(cn *node, spec *toolbarItemMeta) {
	kind, prio := spec.layoutItemKind(false)
	b.tree.SetToolbarItem(cn.lid, kind, prio)
}

func (b *builder) markToolbars() {
	b.markBuildFlag(viewBuildHasToolbars)
}

func (b *builder) recordToolbarMeta(m *toolbarMeta) {
	if len(b.viewBuilds) == 0 || b.tree != b.w.tree {
		return
	}
	c := b.viewBuilds[len(b.viewBuilds)-1]
	m.owner = c
	c.toolbars = append(c.toolbars, m)
	b.markToolbars()
}

func (b *builder) resolveToolbarNode(m *toolbarMeta) *node {
	if m == nil {
		return nil
	}
	if m.tbSlot != nil && b.f.work {
		if n := b.f.version(m.tbSlot); n != nil {
			return n
		}
	}
	return m.tbNode
}

func (b *builder) collectViewToolbars(c *viewBuildCache, skip []int) {
	if !c.hasFlag(viewBuildHasToolbars) {
		return
	}
	for _, m := range c.toolbars {
		if tbNode := b.resolveToolbarNode(m); tbNode != nil {
			b.toolbars = append(b.toolbars, builtToolbar{meta: m, tbNode: tbNode})
		}
	}
	for j, d := range c.views {
		if d.hasFlag(viewBuildHasToolbars) && !slices.Contains(skip, j) {
			b.collectViewToolbars(d, nil)
		}
	}
	b.markToolbars()
}

func (m *toolbarMeta) specFor(idx int, cn *node) *toolbarItemMeta {
	if m == nil || cn == nil {
		return nil
	}
	if idx < len(m.items) && m.items[idx].build == cn.nodeBuild {
		return &m.items[idx]
	}
	for i := range m.items {
		if m.items[i].build == cn.nodeBuild {
			return &m.items[i]
		}
	}
	if m.owner != nil {
		for _, vc := range m.owner.views {
			if vc == nil {
				continue
			}
			if vc.toolbarItem != nil && (vc.root == cn || (vc.root != nil && vc.root.nodeBuild == cn.nodeBuild)) {
				return vc.toolbarItem
			}
			if _, isFE := vc.component.(*forEachSlot); isFE {
				for _, rc := range vc.views {
					if rc != nil && rc.toolbarItem != nil && (rc.root == cn || (rc.root != nil && rc.root.nodeBuild == cn.nodeBuild)) {
						return rc.toolbarItem
					}
				}
			}
		}
	}
	if cn.slot != nil {
		if m.owner != nil {
			for _, vc := range m.owner.views {
				if vc == nil {
					continue
				}
				if vc.toolbarItem != nil && vc.toolbarItem.slot == cn.slot {
					return vc.toolbarItem
				}
				if _, isFE := vc.component.(*forEachSlot); isFE {
					for _, rc := range vc.views {
						if rc != nil && rc.toolbarItem != nil && rc.toolbarItem.slot == cn.slot {
							return rc.toolbarItem
						}
					}
				}
			}
		}
		for i := range m.items {
			if m.items[i].slot == cn.slot {
				return &m.items[i]
			}
		}
	}
	return nil
}

func (b *builder) resolveToolbarTargetNode(id string) *node {
	if id == "" {
		return nil
	}
	if n := b.ids[id]; n != nil {
		return n
	}
	if !b.w.verifying() {
		if s := b.w.slots[layoutKey{id: id}]; s != nil {
			return b.f.version(s)
		}
	}
	return nil
}

func (b *builder) pinToolbarAncestor(target *node, pinned map[*node]bool) map[*node]bool {
	for cur := target; cur != nil && cur.layer == nil; {
		p := b.f.parent(cur)
		if p == nil {
			break
		}
		if p.toolbarOverflow != 0 {
			if pinned == nil {
				pinned = make(map[*node]bool, 4)
			}
			pinned[cur] = true
		}
		cur = p
	}
	return pinned
}

func (b *builder) resolveLayerPinAnchor(L deferredLayer) *node {
	if L.el == nil || L.el.passThrough || L.el.scrim || L.el.sheetEdge != 0 || L.anchor == nil {
		return nil
	}
	if (L.el.at != nil && !L.el.atContextMenu) || (L.el.anchorRect != nil && L.el.triggerID == "") {
		return nil
	}
	anchorNode := L.anchor
	if L.el.popover && L.el.anchorRect == nil && L.el.trigger != nil {
		if t := b.resolveTriggerForLayer(L.el.trigger); t != nil && !t.hidden {
			anchorNode = t
		}
	}
	return anchorNode
}

func (b *builder) collectPinnedToolbarItems(start int, layers []deferredLayer) map[*node]bool {
	var pinned map[*node]bool
	for i := range layers {
		if anchor := b.resolveLayerPinAnchor(layers[i]); anchor != nil {
			pinned = b.pinToolbarAncestor(anchor, pinned)
		}
	}
	for i := start; i < len(b.toolbars); i++ {
		bt := &b.toolbars[i]
		if bt.openMS == nil || !bt.openMS.open || bt.tbNode == nil || bt.tbNode.isHidden() || len(bt.tbNode.children) == 0 {
			continue
		}
		moreNode := bt.tbNode.children[len(bt.tbNode.children)-1]
		if !moreNode.isHidden() && moreNode.allowsContextMenu() {
			pinned = b.pinToolbarAncestor(bt.tbNode, pinned)
		}
	}
	if b.w.composing && b.w.focus != "" {
		if focused := b.resolveToolbarTargetNode(b.w.focus); focused != nil {
			pinned = b.pinToolbarAncestor(focused, pinned)
		}
	}
	for _, entry := range b.w.openSelectableTextMenus() {
		if target := b.resolveToolbarTargetNode(entry.id); target != nil && !target.hidden {
			pinned = b.pinToolbarAncestor(target, pinned)
		}
	}
	return pinned
}

// prepareToolbarsForLayout syncs layout-engine toolbar item kinds/priorities and
// temporarily pins items holding open anchored popups or active IME composition.
func (b *builder) prepareToolbarsForLayout(start int, layers []deferredLayer) {
	if start >= len(b.toolbars) {
		return
	}
	for i := start; i < len(b.toolbars); i++ {
		bt := &b.toolbars[i]
		bt.tbNode = b.resolveToolbarNode(bt.meta)
	}
	pinned := b.collectPinnedToolbarItems(start, layers)
	for i := start; i < len(b.toolbars); i++ {
		bt := &b.toolbars[i]
		tbNode := bt.tbNode
		if tbNode == nil || tbNode.hidden || len(tbNode.children) == 0 {
			continue
		}
		itemCount := len(tbNode.children) - 1
		for idx := range itemCount {
			cn := tbNode.children[idx]
			spec := bt.meta.specFor(idx, cn)
			if spec == nil {
				b.tree.SetToolbarItem(cn.lid, layout.ToolbarItemFixed, 0)
				continue
			}
			kind, prio := spec.layoutItemKind(pinned[cn])
			b.tree.SetToolbarItem(cn.lid, kind, prio)
		}
		moreNode := tbNode.children[itemCount]
		b.tree.SetToolbarItem(moreNode.lid, layout.ToolbarItemOverflow, 0)
	}
}

func (b *builder) enqueueOpenToolbarOverflowLayers(start, layerStart int) {
	if start >= len(b.toolbars) {
		return
	}
	for i := start; i < len(b.toolbars); i++ {
		bt := &b.toolbars[i]
		tbNode := b.resolveToolbarNode(bt.meta)
		bt.tbNode = tbNode
		var moreNode *node
		if tbNode != nil && len(tbNode.children) > 0 {
			moreNode = tbNode.children[len(tbNode.children)-1]
		}
		slot := -1
		if moreNode != nil {
			for j := layerStart; j < len(b.layers); j++ {
				if b.layers[j].el == nil && b.layers[j].anchor == moreNode {
					slot = j
					break
				}
			}
		}
		if tbNode == nil || tbNode.isHidden() || moreNode == nil {
			if slot >= 0 {
				b.dropDeferredLayer(slot)
			}
			continue
		}
		if moreNode.isHidden() || !moreNode.allowsContextMenu() {
			moreNode.expanded = 1
			if slot >= 0 {
				b.dropDeferredLayer(slot)
			}
			continue
		}

		var addWarn func(kind toolbarWarnKind, item, msg string)
		var warnSlot *nodeSlot
		if !b.w.verifying() {
			addWarn = func(kind toolbarWarnKind, item, msg string) {
				if warnSlot == nil {
					warnSlot = b.slotOf(tbNode)
				}
				b.w.pendingToolbarWarn = append(b.w.pendingToolbarWarn, toolbarWarnEntry{
					slot: warnSlot,
					kind: kind,
					item: item,
					msg:  msg,
				})
			}
		}

		ms := bt.openMS
		if ms == nil || !ms.open {
			moreNode.expanded = 1
			if slot >= 0 {
				b.dropDeferredLayer(slot)
			}
			if addWarn != nil {
				for idx := 0; idx < len(tbNode.children)-1; idx++ {
					cn := tbNode.children[idx]
					if cn.hidden || !cn.collapsed {
						continue
					}
					spec := bt.meta.specFor(idx, cn)
					if spec == nil || !spec.canOverflow || spec.kind != tbKindButton || spec.btn.hasTitle() {
						continue
					}
					itemKey := spec.btn.id
					if itemKey == "" {
						itemKey = "#" + strconv.Itoa(idx)
					}
					addWarn(tbWarnEmptyButtonTitle, itemKey, fmt.Sprintf("ui: Toolbar %q button %s needs Label or text for overflow menu", tbNode.id, itemKey))
				}
			}
			continue
		}

		menuID := joinID(moreNode.id, "menu")
		items := buildToolbarOverflowMenuFromNodes(tbNode.id, tbNode, bt.meta, addWarn)
		items = expandMenuItems(items, menuID, menuExpandPopup, true, func(err error) {
			b.f.reportErrs = append(b.f.reportErrs, err)
		})
		prevTh, prevCtx, prevFixedTS := b.th, b.ctx, b.fixedTextScale
		layerTh := b.f.effectiveTheme(moreNode, prevTh)
		if slot >= 0 {
			if b.layers[slot].theme != nil {
				layerTh = b.layers[slot].theme
			}
			b.ctx = b.layers[slot].ctx
		} else {
			b.ctx = b.withStoredControlSize(b.f.effectiveControlSize(moreNode))
		}
		b.th = layerTh
		b.fixedTextScale = moreNode.ts.fixedTextScale
		dl := b.menuLayer(moreNode, ms, items)
		end := slot
		if slot >= 0 {
			dl.ctx, dl.theme = b.layers[slot].ctx, b.layers[slot].theme
			dl.setDeclScope(b.layers[slot].declScope())
		} else {
			dl.ctx, dl.theme = b.withTheme(layerTh), layerTh
		}
		b.th, b.ctx, b.fixedTextScale = prevTh, prevCtx, prevFixedTS
		if slot < 0 {
			end = len(b.layers)
			b.deferFrameworkLayer(dl)
			dl = b.layers[end]
		}
		if relIdx := slices.IndexFunc(b.layers[layerStart:end], func(l deferredLayer) bool {
			return l.el != nil && l.el.scrim
		}); relIdx >= 0 {
			scrimIdx := layerStart + relIdx
			copy(b.layers[scrimIdx+1:end+1], b.layers[scrimIdx:end])
			b.layers[scrimIdx] = dl
		} else if slot >= 0 {
			b.layers[slot] = dl
		}
	}
}

func overflowMenuHasID(items []MenuItem, id string) bool {
	for i := range items {
		if items[i].ID == id {
			return true
		}
	}
	return false
}

func projectButtonMetaToMenuItem(tbID string, idx int, bm toolbarButtonMeta, tbDisabled bool, existing []MenuItem, warn func(kind toolbarWarnKind, item, msg string)) MenuItem {
	var title string
	switch {
	case bm.hasLabel && bm.label != "":
		title = bm.label
	case bm.text != "":
		title = bm.text
	default:
		if bm.id != "" {
			title = bm.id
		} else {
			title = "item" + strconv.Itoa(idx)
		}
		if warn != nil {
			itemKey := bm.id
			if itemKey == "" {
				itemKey = "#" + strconv.Itoa(idx)
			}
			warn(tbWarnEmptyButtonTitle, itemKey, fmt.Sprintf("ui: Toolbar %q button %s needs Label or text for overflow menu", tbID, itemKey))
		}
	}
	id := bm.id
	if id != "" && overflowMenuHasID(existing, id) {
		id = ""
	}
	item := MenuItem{
		ID:          id,
		Title:       title,
		Icon:        bm.icon,
		Destructive: bm.destructive,
		Disabled:    bm.disabled || bm.loading || tbDisabled,
		busy:        bm.loading,
		private:     bm.private,
	}
	if bm.hasSubMenu {
		item.Items = slices.Clone(bm.subMenu)
		if item.Items == nil {
			item.Items = []MenuItem{}
		}
		return item
	}
	item.Action = bm.action
	if bm.isToggle {
		nextChecked := !bm.checked
		onToggle, onClick := bm.onToggle, bm.onClick
		if onToggle != nil || onClick != nil {
			item.OnSelect = func(cx *Cx) {
				if onToggle != nil {
					onToggle(cx, nextChecked)
				}
				if onClick != nil {
					onClick(cx)
				}
			}
		}
		return MenuCheckboxItem(bm.checked, item)
	}
	item.OnSelect = bm.onClick
	return item
}

// Collapsed children are hidden from semantics but can still supply a title.
func toolbarItemPrivate(n *node) bool {
	return n.private || slices.ContainsFunc(n.children, toolbarItemPrivate)
}

func buildToolbarOverflowMenuFromNodes(tbID string, tbNode *node, meta *toolbarMeta, warn func(kind toolbarWarnKind, item, msg string)) []MenuItem {
	var out []MenuItem
	seenOverflow := false
	pendingSep := false
	tbDisabled := meta != nil && (meta.disabled || tbNode.disabled)
	itemCount := len(tbNode.children) - 1
	for i := range itemCount {
		cn := tbNode.children[i]
		spec := meta.specFor(i, cn)
		if spec == nil {
			continue
		}
		if spec.kind == tbKindDivider {
			if !cn.hidden && seenOverflow {
				pendingSep = true
			}
			continue
		}
		if spec.kind == tbKindSpacer || !spec.canOverflow || !cn.collapsed || cn.hidden {
			continue
		}
		switch {
		case len(spec.customOverflow) > 0:
			private := toolbarItemPrivate(cn)
			for _, mi := range spec.customOverflow {
				if mi.Separator {
					if seenOverflow {
						pendingSep = true
					}
					continue
				}
				if pendingSep && seenOverflow {
					out = append(out, MenuSeparator)
					pendingSep = false
				}
				if mi.ID != "" && overflowMenuHasID(out, mi.ID) {
					mi.ID = ""
				}
				if tbDisabled {
					mi.Disabled = true
				}
				mi.private = mi.private || private
				out = append(out, mi)
				seenOverflow = true
			}
		case spec.kind == tbKindButton:
			if pendingSep && seenOverflow {
				out = append(out, MenuSeparator)
				pendingSep = false
			}
			bm := spec.btn
			bm.private = bm.private || toolbarItemPrivate(cn)
			mi := projectButtonMetaToMenuItem(tbID, i, bm, tbDisabled, out, warn)
			out = append(out, mi)
			seenOverflow = true
		}
	}
	if meta != nil && len(meta.staticOverflow) > 0 {
		if len(out) > 0 && !meta.staticOverflow[0].Separator {
			out = append(out, MenuSeparator)
		}
		out = append(out, meta.staticOverflow...)
	}
	return out
}

func (w *windowRuntime) openToolbarOverflowMenu(openerID string, byKey bool, pick int8) {
	st := w.state(openerID)
	if st.menu != nil && (st.menu.builtinText || !st.menu.toolbarOverflow) {
		if st.menu.open {
			w.closeMenu(st.menu, joinID(openerID, "menu"))
		} else if st.menu.builtinText {
			w.untrackBuiltinTextMenu(openerID)
		}
		st.menu = nil
	}
	if st.menu == nil {
		ms := newMenuState()
		ms.toolbarOverflow = true
		st.menu = ms
	}
	ms := st.menu
	ms.toolbarOverflow = true
	st.setOpen(true)
	w.trackToolbarOverflowMenu(openerID)
	w.openMenu(openerID, ms, nil, byKey)
	if pick != 0 {
		ms.pick = pick
	}
}

func (w *windowRuntime) trackToolbarOverflowMenu(openerID string) {
	if openerID == "" || slices.Contains(w.openToolbarMenus, openerID) {
		return
	}
	w.openToolbarMenus = append(w.openToolbarMenus, openerID)
}

func (w *windowRuntime) untrackToolbarOverflowMenu(openerID string) {
	if i := slices.Index(w.openToolbarMenus, openerID); i >= 0 {
		w.openToolbarMenus = slices.Delete(w.openToolbarMenus, i, i+1)
		if len(w.openToolbarMenus) == 0 {
			w.openToolbarMenus = nil
		}
	}
}

func (w *windowRuntime) closeGoneToolbarOverflowMenus(f *frame) {
	if f == nil || len(w.openToolbarMenus) == 0 {
		return
	}
	for i := len(w.openToolbarMenus) - 1; i >= 0; i-- {
		openerID := w.openToolbarMenus[i]
		btn := f.byID.get(openerID)
		menuID := joinID(openerID, "menu")
		menuNode := f.byID.get(menuID)
		if btn != nil && !btn.isHidden() && btn.allowsContextMenu() && menuNode != nil {
			continue
		}
		if st := w.states[openerID]; st != nil && st.menu != nil {
			w.closeMenu(st.menu, menuID)
		} else {
			w.untrackToolbarOverflowMenu(openerID)
		}
	}
}

func (w *windowRuntime) commitToolbarWarnings() {
	if len(w.pendingToolbarWarn) == 0 && len(w.toolbarWarned) == 0 {
		return
	}
	w.pruneToolbarWarnings()
	for _, e := range w.pendingToolbarWarn {
		dup := false
		for _, prev := range w.toolbarWarned {
			if prev.slot == e.slot && prev.kind == e.kind && prev.item == e.item {
				dup = true
				break
			}
		}
		if !dup {
			w.toolbarWarned = append(w.toolbarWarned, toolbarWarnEntry{slot: e.slot, kind: e.kind, item: e.item})
			w.reportOrEnqueueCommitError(errors.New(e.msg))
		}
	}
	if len(w.pendingToolbarWarn) != 0 {
		clear(w.pendingToolbarWarn)
		w.pendingToolbarWarn = w.pendingToolbarWarn[:0]
	}
}

func (w *windowRuntime) pruneToolbarWarnings() {
	if len(w.toolbarWarned) == 0 {
		return
	}
	n := 0
	for _, e := range w.toolbarWarned {
		if e.slot != nil && e.slot.cur != nil && w.slots[e.slot.key] == e.slot {
			w.toolbarWarned[n] = e
			n++
		}
	}
	clear(w.toolbarWarned[n:])
	w.toolbarWarned = w.toolbarWarned[:n]
}

func (b *builder) reservedOverflowScope(id string) (string, bool) {
	for _, r := range b.reservedOverflowIDs {
		if r == id {
			return strings.TrimSuffix(strings.TrimSuffix(id, "overflow"), "/"), true
		}
	}
	return "", false
}

func (b *builder) duplicateIDError(existing, incoming *node, id string) {
	if (existing != nil && existing.toolbarOverflowMore) || (incoming != nil && incoming.toolbarOverflowMore) {
		tbScope := strings.TrimSuffix(strings.TrimSuffix(id, "overflow"), "/")
		b.reservedOverflowError(id, tbScope)
		return
	}
	if tbScope, ok := b.reservedOverflowScope(id); ok {
		b.reservedOverflowError(id, tbScope)
		return
	}
	b.errorf("duplicate element ID %q", id)
}

func (b *builder) reservedOverflowError(id, tbScope string) {
	if tbScope == "" {
		b.errorf("element ID %q is reserved for Toolbar overflow button; rename this item or place it inside a named container", id)
		return
	}
	b.errorf("element ID %q is reserved for Toolbar %q overflow button; rename this item or place it inside a named container", id, tbScope)
}
