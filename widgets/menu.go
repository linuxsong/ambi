package widgets

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/core"
)

var (
	menuSeparatorStyle  = core.NewStyle().Height(1).MarginY(4).Shrink(0).Background(core.ColorBorder).Build()
	menuSlotBoxStyle    = core.NewStyle().Width(16).Height(16).Shrink(0).AlignItems(core.Center).JustifyContent(core.Center).Build()
	menuTextColStyle    = core.NewStyle().Column().Grow(1).MinWidth(0).Gap(1).Build()
	menuGroupColStyle   = core.NewStyle().Column().Shrink(0).Build()
	menuRowTitleStyle   = core.NewStyle().Truncate().Grow(1).Build()
	menuKeyHintStyle    = core.NewStyle().MarginStart(16).Shrink(0).Build()
	menuChevronMargin   = core.NewStyle().MarginStart(16).Shrink(0).Build()
	contextMenuHostBase = core.NewStyle().Column().Build()
)

var namedKeyLabels = map[string]string{
	"backspace": "Backspace",
	"delete":    "Delete",
	"enter":     "Enter",
	"escape":    "Esc",
	"tab":       "Tab",
	"space":     "Space",
	"left":      "Left",
	"right":     "Right",
	"up":        "Up",
	"down":      "Down",
	"home":      "Home",
	"end":       "End",
	"pageup":    "PageUp",
	"pagedown":  "PageDown",
	"insert":    "Insert",
	"menu":      "Menu",
}

func formatMenuShortcut(keys string) string {
	if keys == "" {
		return ""
	}
	ks, err := core.ParseKeystroke(keys)
	if err != nil {
		return keys
	}
	var b strings.Builder
	if ks.Modifiers.Command() {
		b.WriteString("Cmd+")
	}
	if ks.Modifiers.Control() {
		b.WriteString("Ctrl+")
	}
	if ks.Modifiers.Alt() {
		b.WriteString("Alt+")
	}
	if ks.Modifiers.Shift() {
		b.WriteString("Shift+")
	}
	keyText := string(ks.Key)
	if r, size := utf8.DecodeRuneInString(keyText); size == len(keyText) && r != utf8.RuneError {
		b.WriteRune(unicode.ToUpper(r))
	} else {
		b.WriteString(formatNamedKey(keyText))
	}
	return b.String()
}

func formatNamedKey(name string) string {
	if label, ok := namedKeyLabels[name]; ok {
		return label
	}
	return strings.ToUpper(name)
}

func menuChevronDownCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		path := core.NewPath().
			MoveTo(w*0.22, h*0.36).
			LineTo(w*0.50, h*0.66).
			LineTo(w*0.78, h*0.36)
		stroke := core.Stroke{
			Width: max(float32(1.4), w*0.12),
			Cap:   core.CapRound,
			Join:  core.JoinRound,
		}
		p.StrokePath(path, stroke, p.TextColor().Color())
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

func chevronForwardCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		path := core.NewPath()
		if p.LayoutDirection() == core.LayoutDirectionRightToLeft {
			path.MoveTo(w*0.64, h*0.22).
				LineTo(w*0.34, h*0.50).
				LineTo(w*0.64, h*0.78)
		} else {
			path.MoveTo(w*0.36, h*0.22).
				LineTo(w*0.66, h*0.50).
				LineTo(w*0.36, h*0.78)
		}
		stroke := core.Stroke{
			Width: max(float32(1.4), w*0.12),
			Cap:   core.CapRound,
			Join:  core.JoinRound,
		}
		p.StrokePath(path, stroke, p.TextColor().Color())
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

func logicalHorizontalKey(dir core.LayoutDirection, key core.KeyName) core.KeyName {
	if dir != core.LayoutDirectionRightToLeft {
		return key
	}
	switch key {
	case core.KeyLeft:
		return core.KeyRight
	case core.KeyRight:
		return core.KeyLeft
	default:
		return key
	}
}

func menuTypeaheadPrintable(ev core.KeyEvent) string {
	if ev.Modifiers&^core.ModifierShift != 0 {
		return ""
	}
	if ev.Text != "" {
		r, size := utf8.DecodeRuneInString(ev.Text)
		if size == len(ev.Text) && r != utf8.RuneError && unicode.IsPrint(r) && !unicode.IsSpace(r) {
			return strings.ToLower(ev.Text)
		}
	}
	r, size := utf8.DecodeRuneInString(string(ev.Key))
	if size == len(ev.Key) && r != utf8.RuneError && unicode.IsPrint(r) && !unicode.IsSpace(r) {
		return string(unicode.ToLower(r))
	}
	return ""
}

func findMenuTypeahead(items []MenuItem, current int, query string) int {
	n := len(items)
	if n == 0 || query == "" {
		return -1
	}
	q := strings.ToLower(query)
	start := current + 1
	if utf8.RuneCountInString(q) == 1 {
		for k := range n {
			idx := (start + k) % n
			if menuItemChoosable(&items[idx]) && strings.HasPrefix(strings.ToLower(items[idx].Title), q) {
				return idx
			}
		}
		return -1
	}
	if current >= 0 && current < n && menuItemChoosable(&items[current]) &&
		strings.HasPrefix(strings.ToLower(items[current].Title), q) {
		return current
	}
	for k := range n {
		idx := (start + k) % n
		if menuItemChoosable(&items[idx]) && strings.HasPrefix(strings.ToLower(items[idx].Title), q) {
			return idx
		}
	}
	return -1
}

func (mc *menuController) focusedLevelSlice(rootItems []MenuItem) (depth int, items []MenuItem) {
	if !mc.open || len(mc.levels) == 0 {
		return 0, nil
	}
	mc.validatePath(rootItems)
	depth = min(max(mc.focusDepth, 0), len(mc.levels)-1)
	mc.focusDepth = depth
	items = rootItems
	for d := range depth {
		ids := resolveUniqueMenuIDs(items)
		idx, ok := resolveToken(mc.levels[d].openSub, ids, mc.levels[d].structEpoch)
		if !ok || !validSubmenuTarget(d, idx, items) {
			mc.truncate(d + 1)
			return d, items
		}
		items = items[idx].Items
	}
	return depth, items
}

func (mc *menuController) openSubmenuAt(cx *core.Cx, depth, cur int, list []MenuItem, ids resolvedMenuIDs) bool {
	if !validSubmenuTarget(depth, cur, list) {
		return false
	}
	tok := tokenFor(ids, cur, mc.levels[depth].structEpoch)
	subItems := list[cur].Items
	firstIdx := menuStep(subItems, -1, 1)
	alreadyOpen := len(mc.levels) > depth+1 && mc.levels[depth].openSub == tok
	changed := mc.openChild(depth, tok, true, subItems, firstIdx)
	if alreadyOpen {
		if mc.setFocusDepth(cx, depth+1) {
			changed = true
		}
	}
	return changed
}

func (mc *menuController) handleTypeahead(cx *core.Cx, ev core.KeyEvent, list []MenuItem, cur int) (int, bool) {
	ch := menuTypeaheadPrintable(ev)
	if ch == "" {
		return -1, false
	}
	mc.typeaheadTimer.Stop()
	mc.typeaheadSeq++
	seq := mc.typeaheadSeq
	// Repeating the same single letter cycles across matching items.
	if mc.typeaheadBuf != ch {
		mc.typeaheadBuf += ch
	}
	mc.typeaheadTimer = cx.After(menuTypeaheadTimeout, func(*core.Cx) {
		if mc.typeaheadSeq == seq {
			mc.typeaheadTimer = core.TimerHandle{}
			mc.typeaheadBuf = ""
		}
	})
	idx := findMenuTypeahead(list, cur, mc.typeaheadBuf)
	if idx < 0 && mc.typeaheadBuf != ch {
		mc.typeaheadBuf = ch
		idx = findMenuTypeahead(list, cur, ch)
	}
	return idx, idx >= 0
}

func isRepeatActivationKey(ev core.KeyEvent) bool {
	return ev.Repeat && (ev.Key == core.KeyEnter || ev.Key == core.KeySpace)
}

func (mc *menuController) handleMenuKey(cx *core.Cx, rootItems []MenuItem, ev core.KeyEvent) bool {
	if !mc.open {
		return false
	}
	if isRepeatActivationKey(ev) {
		return true
	}
	// Let unmodified Escape propagate to core's LIFO overlay dismiss (L3.5)
	// so nested submenus close one level at a time with focus restoration.
	if ev.Key == core.KeyEscape && ev.Modifiers == core.ModifierNone {
		return false
	}
	mc.cancelTimer()
	mc.aim.clear()
	mc.byKey = true
	if mc.hasLastPtrPos {
		mc.hasKeyAt = true
		mc.keyAt = mc.lastPtrPos
	}
	if ev.Key == core.KeyTab && (ev.Modifiers == core.ModifierNone || ev.Modifiers == core.ModifierShift) {
		mc.closeAll()
		return true
	}
	depth, list := mc.focusedLevelSlice(rootItems)
	if ev.Modifiers&^core.ModifierShift != 0 || len(list) == 0 {
		return true
	}
	ids := resolveUniqueMenuIDs(list)
	lvl := &mc.levels[depth]
	cur, _ := lvl.resolveIndices(ids, lvl.structEpoch)
	key := logicalHorizontalKey(cx.LayoutDirection(), ev.Key)
	changed, moved, nextCur := mc.dispatchMenuNavKey(cx, key, ev, depth, cur, list, ids)
	if moved && mc.validDepth(depth) {
		tok := tokenFor(ids, nextCur, mc.levels[depth].structEpoch)
		mc.levels[depth].active = tok
		if ref := mc.levels[depth].rowRefLookup(tok); ref != nil {
			ref.ScrollIntoView(cx, core.ScrollOptions{})
		}
		if mc.levels[depth].openSub != tok {
			mc.truncate(depth + 1)
		}
		changed = true
	}
	if changed {
		mc.bump()
	}
	return true
}

func (mc *menuController) dispatchMenuNavKey(
	cx *core.Cx,
	key core.KeyName,
	ev core.KeyEvent,
	depth, cur int,
	list []MenuItem,
	ids resolvedMenuIDs,
) (changed, moved bool, nextCur int) {
	switch key {
	case core.KeyDown:
		return false, true, menuStep(list, cur, 1)
	case core.KeyUp:
		start := cur
		if start < 0 {
			start = len(list)
		}
		return false, true, menuStep(list, start, -1)
	case core.KeyHome:
		return false, true, menuStep(list, -1, 1)
	case core.KeyEnd:
		return false, true, menuStep(list, len(list), -1)
	case core.KeyRight:
		return mc.openSubmenuAt(cx, depth, cur, list, ids), false, cur
	case core.KeyLeft:
		if depth > 0 {
			if mc.truncate(depth) {
				mc.setFocusDepth(cx, depth-1)
				return true, false, cur
			}
		}
		return false, false, cur
	case core.KeyEnter, core.KeySpace:
		if cur < 0 || cur >= len(list) || !menuItemChoosable(&list[cur]) {
			return false, false, cur
		}
		if list[cur].Items != nil {
			return mc.openSubmenuAt(cx, depth, cur, list, ids), false, cur
		}
		tok := tokenFor(ids, cur, mc.levels[depth].structEpoch)
		if ref := mc.levels[depth].rowRefLookup(tok); ref != nil {
			ref.Activate(cx)
		}
		return false, false, cur
	default:
		if idx, ok := mc.handleTypeahead(cx, ev, list, cur); ok {
			return false, true, idx
		}
		return false, false, cur
	}
}

type menuRenderOpts struct {
	emitIDs   bool
	scopeID   string
	menuLabel string
	private   bool
	placement core.OverlayPlacement
}

func buildMenuRowStyle(m controlMetrics, it *MenuItem, enabled, highlighted bool) core.Style {
	sb := core.NewStyle().
		Row().AlignItems(core.Center).
		Gap(m.gap + 2).
		MinHeight(max(float32(26), m.minHeight-2)).
		PaddingX(m.buttonPadX - 2).
		Shrink(0)
	if it.Subtitle != "" {
		sb.PaddingY(4)
	}
	if !enabled {
		return sb.TextColor(core.ColorTextMuted).Cursor(core.CursorDefault).Build()
	}
	sb.Cursor(core.CursorPointer)
	if highlighted && it.Destructive {
		return sb.Background(core.ColorDangerFill).TextColor(core.ColorDangerText).Build()
	}
	if highlighted {
		return sb.Background(core.ColorSurfaceHover).TextColor(core.ColorText).Build()
	}
	if it.Destructive {
		return sb.TextColor(core.ColorDanger).Build()
	}
	return sb.TextColor(core.ColorText).Build()
}

func buildMenuCheckMark(it *MenuItem) core.Element {
	slot := core.Div().Style(menuSlotBoxStyle)
	if !it.checked {
		return slot
	}
	switch it.kind {
	case menuItemCheckbox:
		slot.Child(checkmarkCanvas(13))
	case menuItemRadio:
		slot.Child(radioDotCanvas(10))
	case menuItemNormal, menuItemRadioGroup:
	}
	return slot
}

func buildMenuIconSlot(it *MenuItem) core.Element {
	slot := core.Div().Style(menuSlotBoxStyle)
	if icon, ok := core.SingleSlot(it.Icon); ok {
		slot.Child(icon)
	}
	return slot
}

func buildMenuRowTitle(title, subtitle string, fontSize float32, destructiveHighlight, enabled bool) core.Element {
	if subtitle == "" {
		return core.Text(title).Style(menuRowTitleStyle)
	}
	subColor := core.ColorTextMuted
	if enabled && destructiveHighlight {
		subColor = core.ColorDangerText
	}
	subStyle := core.NewStyle().FontSize(max(float32(10), fontSize-2)).TextColor(subColor).Truncate().Build()
	return core.Column(
		core.Text(title).Style(core.NewStyle().Truncate().Build()),
		core.Text(subtitle).Style(subStyle),
	).Style(menuTextColStyle)
}

func buildMenuSectionRow(it *MenuItem, rowID string, emitID, first, private bool, fontSize float32) core.Element {
	sb := core.NewStyle().PaddingX(10).Shrink(0)
	if first {
		sb.PaddingY(2)
	} else {
		sb.PaddingTop(8).PaddingBottom(2)
	}
	row := core.Div(
		core.Text(it.Title).Style(core.NewStyle().FontSize(max(float32(10), fontSize-2)).TextColor(core.ColorTextMuted).Bold().Truncate().Build()),
	).Style(sb.Build())
	if emitID {
		row.ID(rowID)
	}
	if private {
		row.Private()
	}
	sem := core.NewSemantics().Role(core.RoleHeading).Label(it.Title).Build()
	return core.WithSemantics(sem, row)
}

func buildMenuRow(
	cx *core.Cx,
	mc *menuController,
	rootItems []MenuItem,
	levelItems []MenuItem,
	idx int,
	rowID string,
	rowTok menuItemToken,
	rowRef *core.Ref,
	activeIdx int,
	openSubIdx int,
	validLevels int,
	checks, icons bool,
	depth int,
	m controlMetrics,
	opts menuRenderOpts,
) core.Element {
	it := &levelItems[idx]
	lvl := &mc.levels[depth]
	rowGen := lvl.levelGen
	enabled := menuItemChoosable(it)
	highlighted := enabled && idx == activeIdx

	var children []core.Element
	if checks {
		children = append(children, buildMenuCheckMark(it))
	}
	if icons {
		children = append(children, buildMenuIconSlot(it))
	}
	children = append(children, buildMenuRowTitle(it.Title, it.Subtitle, m.fontSize, highlighted && it.Destructive, enabled))

	hasSub := it.Items != nil && depth+1 < maxMenuDepth
	isSubOpen := hasSub && idx == openSubIdx && validLevels > depth+1
	row := core.Div(children...).Disabled(!enabled)
	if rowRef != nil {
		row.Ref(rowRef)
	}
	if opts.emitIDs {
		row.ID(rowID)
	}
	if opts.private {
		row.Private()
	}
	row.Style(buildMenuRowStyle(m, it, enabled, highlighted))
	if enabled {
		row.OnPointer(func(pcx *core.Cx, ev core.PointerEvent) bool {
			mc.handleRowPointer(pcx, ev, levelItems, depth, idx, rowGen, rowTok)
			return false
		})
	}

	sem := core.NewSemantics().Role(menuItemRole(it.kind)).Label(it.Title)
	if it.Subtitle != "" {
		sem.Description(it.Subtitle)
	}
	if it.radioGroup != nil {
		sem.Index(it.radioIndex)
	}
	if it.kind == menuItemCheckbox || it.kind == menuItemRadio {
		if it.checked {
			sem.Checked(core.TriStateTrue)
		} else {
			sem.Checked(core.TriStateFalse)
		}
	}
	if highlighted {
		sem.Selected(true)
	}
	if hasSub {
		sem.Expanded(isSubOpen).HasPopup(core.PopupMenu)
		row.Child(core.Div(chevronForwardCanvas(12)).Style(menuChevronMargin))
		if enabled {
			row.OnClick(func(*core.Cx) {
				mc.cancelTimer()
				mc.aim.clear()
				mc.hasKeyAt = false
				if !mc.validDepth(depth) || mc.levels[depth].levelGen != rowGen {
					return
				}
				if mc.levels[depth].openSub == rowTok && len(mc.levels) > depth+1 {
					mc.truncate(depth + 1)
				} else {
					mc.levels[depth].active = rowTok
					mc.openChild(depth, rowTok, false, it.Items, -1)
				}
				mc.bump()
			})
		}
		if isSubOpen {
			row.Child(renderSubmenuOverlay(cx, mc, rootItems, it.Items, rowID, rowRef, depth, validLevels, opts))
		}
	} else {
		if it.Keys != "" {
			hintColor := core.ColorTextMuted
			if enabled && highlighted && it.Destructive {
				hintColor = core.ColorDangerText
			} else if enabled && it.Destructive {
				hintColor = core.ColorDanger
			}
			row.Child(core.Text(formatMenuShortcut(it.Keys)).Style(
				core.NewStyle().Apply(menuKeyHintStyle).TextColor(hintColor).Build(),
			))
		}
		if enabled {
			onSelect := it.OnSelect
			row.OnClick(func(ccx *core.Cx) {
				mc.closeAll()
				if onSelect != nil {
					onSelect(ccx)
				}
			})
			if hasActionCall(it.Action) {
				row.Action(it.Action)
			}
		}
	}
	el := core.WithSemantics(sem.Build(), row)
	if !enabled {
		// Skip pointer hit-testing on disabled/empty-submenu rows so crossing
		// them does not break the panel's hover chain or reset menu aim.
		return core.IgnorePointer(el)
	}
	return el
}

func renderMenuList(
	cx *core.Cx,
	mc *menuController,
	rootItems []MenuItem,
	levelItems []MenuItem,
	depth int,
	validLevels int,
	opts menuRenderOpts,
) core.Element {
	th := cx.Theme()
	m := resolveControlMetrics(th, cx.ControlSize(), cx.TextScale())
	checks, icons := menuColumns(levelItems)
	ids := resolveUniqueMenuIDs(levelItems)
	desc := buildMenuItemsDesc(levelItems, ids)
	lvl := &mc.levels[depth]
	viewEpoch := lvl.viewEpoch(desc)
	activeIdx, openSubIdx := lvl.resolveIndices(ids, viewEpoch)

	listStyle := core.NewStyle().
		Column().PaddingY(4).MinWidth(160).
		OverflowYScroll().
		Elevation(core.ElevationFloating).
		Border(1, core.ColorBorder).
		Radius(m.radius).
		TextColor(core.ColorText).
		FontSize(m.fontSize).
		FocusRing(core.FocusRingNone).
		Build()

	list := core.Div().Ref(lvl.listRef).Focusable(true).Style(listStyle)
	if opts.emitIDs {
		list.ID("menu")
	}
	if opts.private {
		list.Private()
	}
	list.OnKeyDown(func(kcx *core.Cx, ev core.KeyEvent) bool {
		return mc.handleMenuKey(kcx, rootItems, ev)
	})
	panelGen := lvl.levelGen
	list.OnPointer(func(pcx *core.Cx, ev core.PointerEvent) bool {
		mc.handlePanelPointer(pcx, ev, depth, panelGen)
		return false
	})

	addListChild := func(el core.Element) {
		if opts.emitIDs {
			list.Child(core.WithScopeID("menu", el))
			return
		}
		list.Child(el)
	}

	var curGroup *menuRadioGroup
	var curGroupID string
	var groupDiv *core.DivElement
	var groupSem core.Semantics
	flushGroup := func() {
		if groupDiv != nil {
			addListChild(core.WithSemantics(groupSem, groupDiv))
			curGroup, curGroupID, groupDiv = nil, "", nil
			groupSem = core.Semantics{}
		}
	}

	var activeRef *core.Ref
	for i := range levelItems {
		it := &levelItems[i]
		if it.radioGroup != curGroup {
			flushGroup()
			if it.radioGroup != nil {
				curGroup = it.radioGroup
				curGroupID = ids.groups[i]
				groupDiv = core.Div().Style(menuGroupColStyle)
				if opts.emitIDs {
					groupDiv.ID(curGroupID)
				}
				groupSem = core.NewSemantics().Role(core.RoleGroup).Count(it.radioCount).Build()
			}
		}
		if it.Separator {
			flushGroup()
			list.Child(core.WithSemantics(hiddenSem, core.Div().Style(menuSeparatorStyle)))
			continue
		}
		if it.section {
			flushGroup()
			addListChild(buildMenuSectionRow(it, ids.rows[i], opts.emitIDs, i == 0, opts.private, m.fontSize))
			continue
		}
		tok := tokenFor(ids, i, viewEpoch)
		rowRef := lvl.rowRefForBuild(cx, tok)
		if i == activeIdx && menuItemChoosable(it) {
			activeRef = rowRef
		}
		row := buildMenuRow(cx, mc, rootItems, levelItems, i, ids.rows[i], tok, rowRef, activeIdx, openSubIdx, validLevels, checks, icons, depth, m, opts)
		if groupDiv != nil {
			if opts.emitIDs {
				groupDiv.Child(core.WithScopeID(curGroupID, row))
			} else {
				groupDiv.Child(row)
			}
		} else {
			addListChild(row)
		}
	}
	flushGroup()

	sem := core.NewSemantics().Role(core.RoleMenu)
	if opts.menuLabel != "" {
		sem.Label(opts.menuLabel)
	}
	if activeRef != nil {
		sem.ActiveDescendant(activeRef)
	}
	return core.WithSemantics(sem.Build(), list)
}

func renderSubmenuOverlay(
	_ *core.Cx,
	mc *menuController,
	rootItems []MenuItem,
	subItems []MenuItem,
	subRelID string,
	subRowRef *core.Ref,
	parentDepth int,
	validLevels int,
	opts menuRenderOpts,
) core.Element {
	childDepth := parentDepth + 1
	childGen := mc.levels[childDepth].levelGen
	parentListRef := mc.levels[parentDepth].listRef
	subOpts := opts
	subOpts.scopeID = ""
	if opts.emitIDs {
		subOpts.scopeID = subRelID
	}
	subOpts.menuLabel = ""
	return core.Overlay(core.OverlaySpec{
		AnchorRef:         subRowRef,
		TriggerRef:        parentListRef,
		Placement:         core.OverlayBeside,
		Gap:               2,
		DismissOnEscape:   true,
		DismissOnHidden:   true,
		DismissOnDisabled: true,
		FocusOnOpen:       mc.focusDepth == childDepth,
		RestoreFocus:      true,
		OnPlaced: func(_ *core.Cx, placed core.PlacedOverlay) {
			mc.recordPlaced(childDepth, childGen, placed)
		},
		OnDismiss: func(*core.Cx) {
			mc.cancelTimer()
			mc.aim.clear()
			if mc.truncate(childDepth) {
				mc.bump()
			}
		},
		Content: func(ocx *core.Cx) core.Element {
			if !mc.open || childDepth >= len(mc.levels) || childDepth >= validLevels {
				return nil
			}
			el := renderMenuList(ocx, mc, rootItems, subItems, childDepth, validLevels, subOpts)
			if subOpts.scopeID != "" {
				return core.WithScopeID(subOpts.scopeID, el)
			}
			return el
		},
	})
}

func renderRootMenuOverlay(
	mc *menuController,
	rootItems []MenuItem,
	anchorRef *core.Ref,
	matchWidth bool,
	validLevels int,
	opts menuRenderOpts,
) core.Element {
	rootGen := mc.levels[0].levelGen
	spec := core.OverlaySpec{
		Placement:             opts.placement,
		Gap:                   4,
		MatchWidth:            matchWidth,
		DismissOnOutsideClick: true,
		DismissOnEscape:       true,
		DismissOnHidden:       true,
		DismissOnDisabled:     true,
		FocusOnOpen:           true,
		RestoreFocus:          true,
		OnPlaced: func(_ *core.Cx, placed core.PlacedOverlay) {
			mc.recordPlaced(0, rootGen, placed)
		},
		OnDismiss: func(*core.Cx) {
			mc.closeAll()
		},
		Content: func(ocx *core.Cx) core.Element {
			if !mc.open || len(mc.levels) == 0 {
				return nil
			}
			el := renderMenuList(ocx, mc, rootItems, rootItems, 0, validLevels, opts)
			if opts.emitIDs && opts.scopeID != "" {
				return core.WithScopeID(opts.scopeID, el)
			}
			return el
		},
	}
	switch mc.triggerMode {
	case menuTriggerPoint:
		pt := mc.anchorPos
		spec.Position = &pt
		spec.Gap = 0
		if mc.triggerNode.Valid() {
			spec.TriggerNode = mc.triggerNode
		}
	case menuTriggerRect:
		r := mc.anchorRect
		spec.AnchorRect = &r
		if mc.triggerNode.Valid() {
			spec.TriggerNode = mc.triggerNode
		}
	default:
		spec.AnchorRef = anchorRef
		spec.TriggerRef = anchorRef
	}
	return core.Overlay(spec)
}

func attachMenuLifecycleEffects(ic *core.InitContext, mc *menuController, getState func(*core.Cx) (disabled bool, items []MenuItem)) {
	core.Effect(ic, func(ecx *core.Cx) func() {
		disabled, items := getState(ecx)
		if disabled || len(items) == 0 {
			mc.syncItems(nil)
			mc.closeAll()
			return nil
		}
		mc.syncItems(items)
		return nil
	})
	core.Effect(ic, func(*core.Cx) func() {
		return mc.dispose
	})
}

func openMenuByKey(mc *menuController, items []MenuItem, pickLast bool) {
	var firstIdx int
	if pickLast {
		firstIdx = menuStep(items, len(items), -1)
	} else {
		firstIdx = menuStep(items, -1, 1)
	}
	mc.openRoot(menuTriggerAnchor, core.Point{}, core.Rect{}, 0, true, items, firstIdx)
}

// MenuButtonElement configures a button that opens an anchored popup menu.
type MenuButtonElement struct {
	common   commonConfig
	text     string
	icon     core.Element
	content  core.Element
	emphasis buttonEmphasis
	disabled bool
	label    string
	hasLabel bool
	items    []MenuItem
}

type menuButtonProps struct {
	common     commonConfig
	text       string
	icon       core.Element
	hasIcon    bool
	content    core.Element
	hasContent bool
	emphasis   buttonEmphasis
	disabled   bool
	label      string
	hasLabel   bool
	items      []MenuItem
}

// MenuButton returns a menu button builder displaying text and opening items.
func MenuButton(label string, items ...MenuItem) *MenuButtonElement {
	return &MenuButtonElement{
		text:  label,
		items: cloneMenuItems(items),
	}
}

// Primary selects high-emphasis primary styling (last-wins with Subtle).
func (e *MenuButtonElement) Primary() *MenuButtonElement {
	if e == nil {
		return nil
	}
	e.emphasis = buttonEmphasisPrimary
	return e
}

// Subtle selects borderless low-emphasis styling (last-wins with Primary).
func (e *MenuButtonElement) Subtle() *MenuButtonElement {
	if e == nil {
		return nil
	}
	e.emphasis = buttonEmphasisSubtle
	return e
}

// Icon sets an optional leading icon element on the menu button trigger.
func (e *MenuButtonElement) Icon(icon core.Element) *MenuButtonElement {
	if e == nil {
		return nil
	}
	e.icon = icon
	return e
}

// Content sets a custom single-slot body element replacing default text and chevron.
func (e *MenuButtonElement) Content(el core.Element) *MenuButtonElement {
	if e == nil {
		return nil
	}
	e.content = el
	return e
}

// Label sets the explicit accessible label of the trigger button, suppressing
// visible text fallback even when empty.
func (e *MenuButtonElement) Label(label string) *MenuButtonElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Disabled disables the menu button and closes its popup if open.
func (e *MenuButtonElement) Disabled(disabled bool) *MenuButtonElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// Style appends custom styles onto the menu button trigger.
func (e *MenuButtonElement) Style(styles ...core.Style) *MenuButtonElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the menu button trigger.
func (e *MenuButtonElement) Paint(b core.PaintBindings) *MenuButtonElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the menu button trigger node.
func (e *MenuButtonElement) Ref(r *core.Ref) *MenuButtonElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the menu button trigger and its popup menu as privacy-sensitive.
func (e *MenuButtonElement) Private() *MenuButtonElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the menu button trigger.
func (e *MenuButtonElement) ID(id string) *MenuButtonElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the shell.
func (e *MenuButtonElement) ScopeID(scope string) *MenuButtonElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the shell.
func (e *MenuButtonElement) Key(key string) *MenuButtonElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the shell.
func (e *MenuButtonElement) GlobalKey(key core.GlobalKey) *MenuButtonElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

type menuButtonComp struct {
	props         core.ReadSource[menuButtonProps]
	mc            *menuController
	ownTriggerRef *core.Ref
}

func newMenuButtonComp(ic *core.InitContext, props core.ReadSource[menuButtonProps]) *menuButtonComp {
	c := &menuButtonComp{
		props:         props,
		mc:            newMenuController(),
		ownTriggerRef: core.NewRef(),
	}
	attachMenuLifecycleEffects(ic, c.mc, func(ecx *core.Cx) (bool, []MenuItem) {
		p := c.props.Get(ecx)
		norm, ok := usableMenuItems(p.items)
		return p.disabled || !ok, norm
	})
	return c
}

func (c *menuButtonComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	_ = c.mc.rev.Get(cx)

	items, usable := usableMenuItems(p.items)
	effectiveDisabled := p.disabled || !usable
	isOpen := c.mc.open && !effectiveDisabled
	validLevels := 0
	if isOpen {
		validLevels = c.mc.validLevelCount(items)
	}

	th := cx.Theme()
	m := resolveControlMetrics(th, cx.ControlSize(), cx.TextScale())
	iconOnly := p.hasIcon && !p.hasContent && p.text == ""
	bp := buttonProps{
		iconOnly:   iconOnly,
		emphasis:   p.emphasis,
		disabled:   effectiveDisabled,
		hasLeading: p.hasIcon,
		hasContent: p.hasContent,
		text:       p.text,
	}

	var body []core.Element
	if p.hasIcon {
		body = append(body, p.icon)
	}
	switch {
	case p.hasContent:
		body = append(body, p.content)
	case p.text != "":
		body = append(body, core.Text(p.text).Style(btnTextTruncateStyle), menuChevronDownCanvas(12))
	}

	anchorRef := c.ownTriggerRef
	if p.common.ident.ref != nil {
		anchorRef = p.common.ident.ref
	}
	btn := core.Div(body...).Disabled(effectiveDisabled).Focusable(!effectiveDisabled).Ref(anchorRef)
	if !p.hasIcon && !p.hasContent && p.text != "" {
		btn.Style(core.NewStyle().Gap(m.gap).Build())
	}
	cfg := p.common
	cfg.ident.ref = nil
	applyRootVisual(btn, buildButtonStyle(th, m, &bp), cfg)

	if !effectiveDisabled {
		btn.OnClick(func(*core.Cx) {
			if c.mc.open {
				c.mc.closeAll()
				return
			}
			c.mc.openRoot(menuTriggerAnchor, core.Point{}, core.Rect{}, 0, false, items, -1)
		})
		btn.OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
			if isRepeatActivationKey(ev) {
				return true
			}
			if c.mc.open || ev.Modifiers != core.ModifierNone {
				return false
			}
			switch ev.Key {
			case core.KeyDown, core.KeyEnter, core.KeySpace:
				openMenuByKey(c.mc, items, false)
				return true
			case core.KeyUp:
				openMenuByKey(c.mc, items, true)
				return true
			default:
				return false
			}
		})
	}

	semLabel := p.text
	if p.hasLabel {
		semLabel = p.label
	}
	if isOpen {
		opts := menuRenderOpts{
			emitIDs:   p.common.ident.id != "",
			scopeID:   p.common.ident.id,
			menuLabel: semLabel,
			private:   p.common.ident.private,
			placement: core.OverlayBelow,
		}
		btn.Child(renderRootMenuOverlay(c.mc, items, anchorRef, true, validLevels, opts))
	}
	sem := core.NewSemantics().Role(core.RoleButton)
	if usable {
		sem.HasPopup(core.PopupMenu).Expanded(isOpen)
	}
	if p.hasLabel || semLabel != "" {
		sem.Label(semLabel)
	}
	return core.WithSemantics(sem.Build(), btn)
}

// Element freezes the MenuButton builder into a stateful core.Element.
func (e *MenuButtonElement) Element() core.Element {
	if e == nil {
		return nil
	}
	icon, hasIcon := core.SingleSlot(e.icon)
	content, hasContent := core.SingleSlot(e.content)
	p := menuButtonProps{
		common:     e.common.freeze(),
		text:       e.text,
		icon:       icon,
		hasIcon:    hasIcon,
		content:    content,
		hasContent: hasContent,
		emphasis:   e.emphasis,
		disabled:   e.disabled,
		label:      e.label,
		hasLabel:   e.hasLabel,
		items:      cloneMenuItems(e.items),
	}
	return applyMountedIdentity(core.MountWith(p, newMenuButtonComp), p.common.ident)
}

// ContextMenuElement wraps a child element with a popup menu triggered by
// secondary click, Shift+F10, the Menu key, or accessibility context-menu actions.
type ContextMenuElement struct {
	common   commonConfig
	items    []MenuItem
	child    core.Element
	disabled bool
}

type contextMenuProps struct {
	common   commonConfig
	items    []MenuItem
	child    core.Element
	disabled bool
}

// ContextMenu returns a context-menu wrapper around child displaying items.
func ContextMenu(items []MenuItem, child core.Element) *ContextMenuElement {
	return &ContextMenuElement{
		items: cloneMenuItems(items),
		child: child,
	}
}

// Disabled suppresses context-menu opening and closes any open menu.
func (e *ContextMenuElement) Disabled(disabled bool) *ContextMenuElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// Style appends custom styles onto the context-menu host container.
func (e *ContextMenuElement) Style(styles ...core.Style) *ContextMenuElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the context-menu host container.
func (e *ContextMenuElement) Paint(b core.PaintBindings) *ContextMenuElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the context-menu host container node.
func (e *ContextMenuElement) Ref(r *core.Ref) *ContextMenuElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the host container and popup menu as privacy-sensitive.
func (e *ContextMenuElement) Private() *ContextMenuElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the host container.
func (e *ContextMenuElement) ID(id string) *ContextMenuElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the shell.
func (e *ContextMenuElement) ScopeID(scope string) *ContextMenuElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the shell.
func (e *ContextMenuElement) Key(key string) *ContextMenuElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the shell.
func (e *ContextMenuElement) GlobalKey(key core.GlobalKey) *ContextMenuElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

type contextMenuComp struct {
	props core.ReadSource[contextMenuProps]
	mc    *menuController
}

func newContextMenuComp(ic *core.InitContext, props core.ReadSource[contextMenuProps]) *contextMenuComp {
	c := &contextMenuComp{
		props: props,
		mc:    newMenuController(),
	}
	attachMenuLifecycleEffects(ic, c.mc, func(ecx *core.Cx) (bool, []MenuItem) {
		p := c.props.Get(ecx)
		norm, ok := usableMenuItems(p.items)
		return p.disabled || !ok, norm
	})
	return c
}

func (c *contextMenuComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	_ = c.mc.rev.Get(cx)

	items, usable := usableMenuItems(p.items)
	isOpen := c.mc.open && !p.disabled && usable
	validLevels := 0
	if isOpen {
		validLevels = c.mc.validLevelCount(items)
	}

	host := core.Div(p.child)
	applyRootVisual(host, contextMenuHostBase, p.common)
	if !p.disabled {
		host.OnContextMenu(func(_ *core.Cx, ev core.ContextMenuEvent) bool {
			if !usable {
				c.mc.closeAll()
				return true
			}
			byKey := ev.Source == core.ContextMenuKeyboard
			firstIdx := -1
			if byKey {
				firstIdx = menuStep(items, -1, 1)
			}
			if ev.Source == core.ContextMenuPointer || rectEmpty(ev.AnchorRect) {
				c.mc.openRoot(menuTriggerPoint, ev.Position, core.Rect{}, ev.AnchorNode, byKey, items, firstIdx)
			} else {
				c.mc.openRoot(menuTriggerRect, ev.Position, ev.AnchorRect, ev.AnchorNode, byKey, items, firstIdx)
			}
			return true
		})
	}
	if isOpen {
		opts := menuRenderOpts{
			emitIDs:   p.common.ident.id != "",
			scopeID:   p.common.ident.id,
			private:   p.common.ident.private,
			placement: core.OverlayBelow,
		}
		host.Child(renderRootMenuOverlay(c.mc, items, nil, false, validLevels, opts))
	}
	return host
}

// Element freezes the ContextMenu builder into a stateful core.Element.
func (e *ContextMenuElement) Element() core.Element {
	if e == nil {
		return nil
	}
	child, _ := core.SingleSlot(e.child)
	p := contextMenuProps{
		common:   e.common.freeze(),
		items:    cloneMenuItems(e.items),
		child:    child,
		disabled: e.disabled,
	}
	return applyMountedIdentity(core.MountWith(p, newContextMenuComp), p.common.ident)
}

func applyMountedIdentity[C core.Component](m core.Mounted[C], id elemIdentity) core.Element {
	if id.hasKey {
		m = m.Key(id.key)
	}
	if id.globalKey.Valid() {
		m = m.GlobalKey(id.globalKey)
	}
	if id.scopeID != "" {
		m = m.ScopeID(id.scopeID)
	}
	return m
}
