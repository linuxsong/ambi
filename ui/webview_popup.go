package ui

import (
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/internal/platform"
)

// Composited WebView page popups (<select> option menus and context menus,
// ADR-090 stage 3). Popups are mounted as Anchored layers so they can extend
// beyond the WebView bounds, flip against window edges, and participate in
// floating popup elevation (ADR-087).

type webOptionPopup struct {
	reqID        uint64
	menu         *platform.WebViewOptionMenu
	active       int
	focusPending bool
	answered     bool
}

type webContextPopup struct {
	reqID        uint64
	menu         *platform.WebViewContextMenu
	ms           *menuState
	focusPending bool
	answered     bool
}

func (w *windowRuntime) webPopupAllowed(st *hostState) bool {
	if st == nil || w.isModalBlocked() || w.hidden || st.declDisabled || st.stopped ||
		st.lastSpec.Disabled || !w.webDialogVisible(st) {
		return false
	}
	if f := w.presented; f != nil {
		if n := f.byID.get(st.id); n != nil && f.blocked(n) {
			return false
		}
	}
	return true
}

func hasWebContextLeaf(items []platform.WebViewContextMenuItem, depth int) bool {
	for _, it := range items {
		if it.Separator {
			continue
		}
		if len(it.Submenu) > 0 {
			if depth+1 >= maxMenuDepth {
				continue
			}
			if hasWebContextLeaf(it.Submenu, depth+1) {
				return true
			}
			continue
		}
		return true
	}
	return false
}

func (w *windowRuntime) webOptionMenuEvent(st *hostState, ev platform.WebViewEvent) {
	if !w.webPopupAllowed(st) || ev.OptionMenu == nil || len(ev.OptionMenu.Items) == 0 {
		if st != nil {
			w.sendHostCommand(st.id, platform.WebViewCommand{
				Kind:  platform.WebViewCmdOptionSelect,
				ReqID: ev.ReqID,
				OK:    false,
				Index: -1,
			})
		}
		return
	}
	w.cancelAllWebPopups()
	active := -1
	for i, it := range ev.OptionMenu.Items {
		if !it.Group && !it.Disabled && it.Selected {
			active = i
			break
		}
	}
	if active < 0 {
		active = webOptionStep(ev.OptionMenu.Items, -1, 1)
	}
	st.optMenu = &webOptionPopup{
		reqID:        ev.ReqID,
		menu:         ev.OptionMenu,
		active:       active,
		focusPending: true,
	}
	w.markDirty()
}

func (w *windowRuntime) webContextMenuEvent(st *hostState, ev platform.WebViewEvent) {
	if !w.webPopupAllowed(st) || ev.ContextMenu == nil || !hasWebContextLeaf(ev.ContextMenu.Items, 0) {
		if st != nil {
			w.sendHostCommand(st.id, platform.WebViewCommand{
				Kind:  platform.WebViewCmdContextAction,
				ReqID: ev.ReqID,
				OK:    false,
			})
		}
		return
	}
	w.cancelAllWebPopups()
	ms := newMenuState()
	ms.open, ms.returnTo = true, st.id
	st.ctxMenu = &webContextPopup{
		reqID:        ev.ReqID,
		menu:         ev.ContextMenu,
		ms:           ms,
		focusPending: true,
	}
	w.markDirty()
}

func (w *windowRuntime) answerWebOptionPopup(st *hostState, op *webOptionPopup, ok bool, index int, restoreFocus bool) {
	w.answerWebOptionPopupWhile(st, op, ok, index, restoreFocus, nil, nil)
}

func (w *windowRuntime) answerWebOptionPopupWith(st *hostState, op *webOptionPopup, ok bool, index int, restoreFocus bool, replySink *[]pendingHostReply) {
	w.answerWebOptionPopupWhile(st, op, ok, index, restoreFocus, replySink, nil)
}

func (w *windowRuntime) markWebPopupDirty() {
	if w.isClosingOrClosed() {
		return
	}
	if w.hidden {
		w.markDirtyNoFrame()
	} else {
		w.markDirty()
	}
}

func (w *windowRuntime) answerWebOptionPopupWhile(st *hostState, op *webOptionPopup, ok bool, index int, restoreFocus bool, replySink *[]pendingHostReply, keepGoing func() bool) {
	if st == nil || op == nil || op.answered {
		return
	}
	op.answered = true
	if st.optMenu == op {
		st.optMenu = nil
	}
	if !w.closed && !w.closedHosts[st.id] && w.hosts[st.id] == st {
		cmd := platform.WebViewCommand{
			Kind:  platform.WebViewCmdOptionSelect,
			ReqID: op.reqID,
			OK:    ok,
			Index: index,
		}
		if replySink != nil {
			*replySink = append(*replySink, pendingHostReply{st: st, cmd: cmd})
		} else {
			w.sendHostCommand(st.id, cmd)
			if keepGoing != nil && !keepGoing() {
				w.markWebPopupDirty()
				return
			}
		}
	}
	if !w.isClosingOrClosed() && restoreFocus && onOrIn(w.focus, joinID(st.id, "options")) {
		w.setFocus(st.id, false)
	}
	w.markWebPopupDirty()
}

func (w *windowRuntime) answerWebContextPopup(st *hostState, cp *webContextPopup, ok bool, action uint32, restoreFocus bool) {
	w.answerWebContextPopupWhile(st, cp, ok, action, restoreFocus, nil, nil)
}

func (w *windowRuntime) answerWebContextPopupWith(st *hostState, cp *webContextPopup, ok bool, action uint32, restoreFocus bool, replySink *[]pendingHostReply) {
	w.answerWebContextPopupWhile(st, cp, ok, action, restoreFocus, replySink, nil)
}

func (w *windowRuntime) answerWebContextPopupWhile(st *hostState, cp *webContextPopup, ok bool, action uint32, restoreFocus bool, replySink *[]pendingHostReply, keepGoing func() bool) {
	if st == nil || cp == nil || cp.answered {
		return
	}
	cp.answered = true
	if cp.ms != nil {
		w.clearMenuPointerState(cp.ms)
		cp.ms.open = false
		cp.ms.resetStack()
	}
	if st.ctxMenu == cp {
		st.ctxMenu = nil
	}
	if !w.closed && !w.closedHosts[st.id] && w.hosts[st.id] == st {
		cmd := platform.WebViewCommand{
			Kind:   platform.WebViewCmdContextAction,
			ReqID:  cp.reqID,
			OK:     ok,
			Action: action,
		}
		if replySink != nil {
			*replySink = append(*replySink, pendingHostReply{st: st, cmd: cmd})
		} else {
			w.sendHostCommand(st.id, cmd)
			if keepGoing != nil && !keepGoing() {
				w.markWebPopupDirty()
				return
			}
		}
	}
	if !w.isClosingOrClosed() && restoreFocus && onOrIn(w.focus, joinID(st.id, "menu")) {
		w.setFocus(st.id, false)
	}
	w.markWebPopupDirty()
}

// cancelWebPopups cancels any open page option menu or context menu on st.
func (w *windowRuntime) cancelWebPopups(st *hostState) {
	w.cancelWebPopupsWhile(st, nil)
}

func (w *windowRuntime) cancelWebPopupsWith(st *hostState, replySink *[]pendingHostReply) {
	w.cancelWebPopupsWithWhile(st, replySink, nil)
}

func (w *windowRuntime) cancelWebPopupsWhile(st *hostState, keepGoing func() bool) {
	w.cancelWebPopupsWithWhile(st, nil, keepGoing)
}

func (w *windowRuntime) cancelWebPopupsWithWhile(st *hostState, replySink *[]pendingHostReply, keepGoing func() bool) {
	if st == nil || w.closed || (keepGoing != nil && !keepGoing()) {
		return
	}
	if st.optMenu != nil {
		w.answerWebOptionPopupWhile(st, st.optMenu, false, -1, true, replySink, keepGoing)
	}
	if st.ctxMenu != nil {
		if w.closed || (keepGoing != nil && !keepGoing()) {
			return
		}
		w.answerWebContextPopupWhile(st, st.ctxMenu, false, 0, true, replySink, keepGoing)
	}
}

func (w *windowRuntime) cancelAllWebPopups() {
	w.cancelAllWebPopupsWhile(nil)
}

func (w *windowRuntime) cancelAllWebPopupsWhile(keepGoing func() bool) {
	for _, id := range slices.Clone(w.hostOrder) {
		if w.closed || w.hosts == nil || (keepGoing != nil && !keepGoing()) {
			return
		}
		if st := w.hosts[id]; st != nil {
			w.cancelWebPopupsWhile(st, keepGoing)
		}
	}
}

// endWebPopups drops popup state when the web content process terminated
// (the platform has already discarded its pending menu objects).
func (w *windowRuntime) endWebPopups(st *hostState) {
	if st == nil {
		return
	}
	changed := false
	if op := st.optMenu; op != nil {
		op.answered = true
		st.optMenu = nil
		if onOrIn(w.focus, joinID(st.id, "options")) {
			w.setFocus(st.id, false)
		}
		changed = true
	}
	if cp := st.ctxMenu; cp != nil {
		cp.answered = true
		if cp.ms != nil {
			w.clearMenuPointerState(cp.ms)
			cp.ms.open = false
			cp.ms.resetStack()
		}
		st.ctxMenu = nil
		if onOrIn(w.focus, joinID(st.id, "menu")) {
			w.setFocus(st.id, false)
		}
		changed = true
	}
	if changed {
		w.markDirty()
	}
}

func webOptionSelectable(it platform.WebViewOptionItem) bool {
	return !it.Group && !it.Disabled
}

func webOptionStep(items []platform.WebViewOptionItem, from, dir int) int {
	for i := from + dir; i >= 0 && i < len(items); i += dir {
		if webOptionSelectable(items[i]) {
			return i
		}
	}
	return -1
}

// enqueueWebPopupLayers appends Anchored layers for any WebView hosts placed
// since *hostCursor that currently have an open option menu or context menu.
func (b *builder) enqueueWebPopupLayers(hostCursor *int) {
	if *hostCursor >= len(b.f.hosts) {
		return
	}
	w := b.w
	if w.hidden {
		*hostCursor = len(b.f.hosts)
		return
	}
	for ; *hostCursor < len(b.f.hosts); *hostCursor++ {
		n := b.f.hosts[*hostCursor]
		st := w.webViewHost(n)
		if st == nil || (st.optMenu == nil && st.ctxMenu == nil) || n.isHidden() || n.disabled || n.wv.stopped {
			continue
		}
		g := b.f.window(n)
		if !g.shows(n.contentBox()) {
			continue
		}
		cb := g.rect(n.contentBox()) // the layers' anchor, in window coordinates
		prevTh, prevCtx, prevFixedTS := b.th, b.ctx, b.fixedTextScale
		b.th = b.f.effectiveTheme(n, prevTh)
		b.ctx = b.withStoredControlSize(b.f.effectiveControlSize(n))
		b.fixedTextScale = n.ts.fixedTextScale
		if st.optMenu != nil {
			b.addWebOptionMenuLayer(n, st, st.optMenu, cb)
		}
		if st.ctxMenu != nil {
			b.addWebContextMenuLayer(n, st, st.ctxMenu, cb)
		}
		b.th, b.ctx, b.fixedTextScale = prevTh, prevCtx, prevFixedTS
	}
}

func (b *builder) addWebOptionMenuLayer(n *node, st *hostState, op *webOptionPopup, cb Rect) {
	th := b.th
	items := op.menu.Items
	menuFull := joinID(n.id, "options")

	choose := func(cx *Cx, idx int) {
		cx.w.answerWebOptionPopup(st, op, true, idx, true)
	}
	dismiss := func(cx *Cx) {
		cx.w.answerWebOptionPopup(st, op, false, -1, true)
	}

	m := b.controlMetricsForNode(n)
	list := Div().ID("options").Role(RoleList).Column().PaddingY(4).MaxHeight(280).OverflowYScroll().
		Background(th.Surface).Border(1, th.Border).Radius(m.radius).Shadow(shadowMdPreset).
		TextColor(th.Text).Focusable()
	list.defaults = new(Style).applyControlBodyDefaults(m.fontSize)

	moveTo := func(cx *Cx, next int) {
		if next >= 0 && next < len(items) && next != op.active {
			op.active = next
			cx.ScrollIntoView(joinID(menuFull, "opt"+strconv.Itoa(next)), ScrollOptions{})
			cx.w.markDirty()
		}
	}
	list.onKeyDown = func(cx *Cx, e KeyEvent) bool {
		if e.Mods != 0 {
			return false
		}
		switch e.Key {
		case KeyDown:
			moveTo(cx, webOptionStep(items, op.active, 1))
			return true
		case KeyUp:
			start := op.active
			if start < 0 {
				start = len(items)
			}
			moveTo(cx, webOptionStep(items, start, -1))
			return true
		case KeyHome:
			moveTo(cx, webOptionStep(items, -1, 1))
			return true
		case KeyEnd:
			moveTo(cx, webOptionStep(items, len(items), -1))
			return true
		case KeyEnter, KeySpace:
			if op.active >= 0 && op.active < len(items) && webOptionSelectable(items[op.active]) {
				choose(cx, op.active)
			}
			return true
		case KeyTab:
			dismiss(cx)
			return true
		}
		return false
	}

	for i, it := range items {
		i := i
		id := "opt" + strconv.Itoa(i)
		if it.Group {
			list.Child(Div().ID(id).Row().AlignItems(Center).PaddingX(m.selectPadX).MinHeight(24).Shrink(0).
				Child(Text(it.Label).TextRole(TextRoleCaption).FontWeight(Semibold).TextColor(th.TextMuted).Truncate()))
			continue
		}
		row := Div().ID(id).Row().AlignItems(Center).PaddingX(m.selectPadX).MinHeight(m.menuRowMinH).Shrink(0).
			Role(RoleButton).Selected(it.Selected).Disabled(it.Disabled)
		if !it.Disabled {
			row.Cursor(CursorPointer).
				HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
				OnClick(func(cx *Cx) { choose(cx, i) })
		} else {
			row.TextColor(th.TextMuted)
		}
		if it.Selected {
			row.TextColor(th.Accent).Bold()
		}
		if i == op.active && !it.Disabled {
			row.Background(th.SurfaceHover)
		}
		row.Child(Text(it.Label).Truncate())
		list.Child(row)
	}

	popupMotion(list, th)
	anchor := Rect{
		X:      cb.X + op.menu.Anchor.X,
		Y:      cb.Y + op.menu.Anchor.Y,
		Width:  max(op.menu.Anchor.W, 1),
		Height: max(op.menu.Anchor.H, 1),
	}
	a := Anchored(list).AnchorRect(anchor).MatchWidth().OnDismiss(dismiss)
	a.popup = true
	b.deferFrameworkLayer(deferredLayer{
		el:       a,
		anchor:   n,
		owner:    n.owner,
		scope:    n.id,
		ts:       n.ts,
		disabled: n.disabled,
	})
}

func (b *builder) addWebContextMenuLayer(n *node, st *hostState, cp *webContextPopup, cb Rect) {
	menuID := joinID(n.id, "menu")
	items := b.webContextMenuItems(st, cp, cp.menu.Items, 0)
	items = expandMenuItems(items, menuID, menuExpandPopup, true, func(err error) {
		b.f.reportErrs = append(b.f.reportErrs, err)
	})
	if len(items) == 0 {
		return
	}

	prevFixedTS := b.fixedTextScale
	b.fixedTextScale = n.ts.fixedTextScale
	list := b.menuList(cp.ms, menuID, items, 0, false)
	b.fixedTextScale = prevFixedTS
	list.Focusable()
	list.onKeyDown = func(cx *Cx, e KeyEvent) bool {
		e.Key = cx.LayoutDirection().logicalHorizontalKey(e.Key)
		handled := cx.w.menuKey(cp.ms, menuID, items, e, false)
		if !cp.ms.open && !cp.answered {
			cx.w.answerWebContextPopup(st, cp, false, 0, false)
		}
		return handled
	}

	at := Point{X: cb.X + cp.menu.X, Y: cb.Y + cp.menu.Y}
	a := Anchored(list).OnDismiss(func(cx *Cx) {
		cx.w.answerWebContextPopup(st, cp, false, 0, true)
	})
	a.popup = true
	a.menuHook = &menuLayerHook{ms: cp.ms, depth: 0}
	a.at, a.atContextMenu = &at, true
	b.deferFrameworkLayer(deferredLayer{
		el:       a,
		anchor:   n,
		owner:    n.owner,
		scope:    n.id,
		ts:       n.ts,
		disabled: n.disabled,
	})
}

func (b *builder) webContextMenuItems(st *hostState, cp *webContextPopup, src []platform.WebViewContextMenuItem, depth int) []MenuItem {
	out := make([]MenuItem, 0, len(src))
	for _, it := range src {
		if it.Separator {
			if len(out) > 0 && !out[len(out)-1].Separator {
				out = append(out, MenuItem{Separator: true})
			}
			continue
		}
		if len(it.Submenu) > 0 {
			if depth+1 >= maxMenuDepth {
				continue
			}
			sub := b.webContextMenuItems(st, cp, it.Submenu, depth+1)
			if len(sub) == 0 {
				continue
			}
			out = append(out, MenuItem{
				Title:    it.Label,
				Items:    sub,
				Disabled: it.Disabled,
			})
			continue
		}
		actID := it.Action
		item := MenuItem{
			Title:    it.Label,
			Disabled: it.Disabled,
			OnSelect: func(cx *Cx) {
				cx.w.answerWebContextPopup(st, cp, true, actID, true)
			},
		}
		if it.Checked {
			item = MenuCheckboxItem(true, item)
		}
		out = append(out, item)
	}
	for len(out) > 0 && out[len(out)-1].Separator {
		out = out[:len(out)-1]
	}
	return out
}

// focusWebPopups moves keyboard focus into newly opened WebView option menus
// or context menus so keyboard navigation works immediately.
func (w *windowRuntime) focusWebPopups(f *frame) {
	for _, n := range f.hosts {
		st := w.hosts[n.id]
		if st == nil {
			continue
		}
		if op := st.optMenu; op != nil && op.focusPending {
			if target := f.byID.get(joinID(n.id, "options")); target != nil && !f.blocked(target) {
				op.focusPending = false
				w.leavePreedit(target.id)
				w.setFocus(target.id, false)
			}
		}
		if cp := st.ctxMenu; cp != nil && cp.focusPending {
			if target := f.byID.get(joinID(n.id, "menu")); target != nil && !f.blocked(target) {
				cp.focusPending = false
				w.leavePreedit(target.id)
				w.setFocus(target.id, false)
			}
		}
	}
}
