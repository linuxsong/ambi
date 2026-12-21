package ui

import (
	"errors"

	"github.com/linuxsong/ambi/internal/platform"
)

// press runs the default Agent/AX action. A collection can open an item
// independently of the selection made by clicking it.
func (w *windowRuntime) press(n *node) error {
	if w.dismissForActivation(n) {
		return nil
	}
	if n.hasTextClick() {
		w.cancelTextClick()
		anchor := w.textClickAnchor(n, nil)
		center := anchor.Center()
		w.runTextClick(n, TextClickEvent{X: center.X, Y: center.Y, Anchor: anchor})
		return nil
	}
	if l, i, status := n.liveCollectionItemState(); l != nil {
		if err := collectionStatusError(status); err != nil {
			return err
		}
		if l.activate != nil {
			l.activate(w.nodeContext(n), i)
			w.afterHandler(n.owner, causeEvent, n.id)
			return nil
		}
	}
	return w.activate(n)
}

// activate runs a node's click action.
func (w *windowRuntime) activate(n *node) error {
	if n.role == RoleRadio && n.checked == 1 {
		return nil
	}
	owner := n.owner
	var radioTarget radioSelectTarget
	if n.role == RoleRadio {
		if g := w.presented.radioGroup(n); g != nil {
			owner = g.owner
			radioTarget = w.presented.radioTarget(g.nodeBuild)
		}
	}
	cx := w.targetContext(owner, n)
	cx.radioTarget = radioTarget
	barItem := false
	if isMenuItemRole(n.role) && n.expanded == 0 {
		barItem = w.menuItemChosen(n) // closes its menu before the item runs
	}
	if n.toggle != nil {
		n.toggle(cx)
	}
	if n.onClick != nil {
		n.onClick(cx)
	}
	var err error
	if n.action != nil {
		if act, ok := n.action.(builtinTextMenuAction); ok {
			act.run(w)
		} else if barItem {
			err = w.dispatchMenuItem(n.action)
		} else {
			err = w.dispatch(n, n.action)
		}
		if err != nil {
			w.app.reportError(err)
		} else if t, ok := n.action.(thenCall); ok && t.then != nil {
			t.then(cx) // a Dialog's OnDismiss
		}
	}
	w.afterHandler(owner, causeEvent, n.id)
	return err
}

// setNodeExpanded changes an expandable node through the same action as
// its disclosure control.
func (w *windowRuntime) setNodeExpanded(n *node, open bool) error {
	if (n.expanded == 2) == open {
		return nil
	}
	if n.hasTextClick() {
		return w.press(n)
	}
	if w.dismissForActivation(n) {
		return nil
	}
	if list, index := n.collectionItem(); list != nil && list.tree != nil {
		list.tree.expand(w.nodeContext(n), index, open)
		w.afterHandler(n.owner, causeEvent, n.id)
		return nil
	}
	return w.activate(n)
}

// dispatch delivers an action along the ancestor chain starting at from,
// then to application-level handlers.
func (w *windowRuntime) dispatch(from *node, call ActionCall) error {
	if call == nil {
		return errors.New("ui: missing action")
	}
	if a, ok := call.(*Action); ok && a.actionMeta() == nil {
		return errors.New("ui: invalid action")
	}
	name := call.actionName()
	callMeta := actionMetaOfCall(call)
	for n := from; n != nil; n = w.presented.parent(n) {
		for _, h := range n.handlers {
			if h.name == name && (callMeta == nil || h.meta == nil || h.meta == callMeta) {
				err := h.run(w.targetContext(n.owner, from), call.actionArg())
				w.afterHandler(n.owner, causeAction, name)
				return err
			}
		}
	}
	if h, ok := w.app.handlers[name]; ok && (callMeta == nil || h.meta == nil || h.meta == callMeta) {
		err := h.run(w.targetContext(w.root, from), call.actionArg())
		w.afterHandler(w.root, causeAction, name)
		return err
	}
	return ErrNoHandler{Action: name}
}

func (w *windowRuntime) dispatchFromFocus(call ActionCall, _ *node) error {
	from := w.focusedNode()
	if from == nil {
		from = w.rootElement()
	}
	return w.dispatch(from, call)
}

// dispatchIndirect delivers an action that no element triggered (key
// bindings, menu items, Agent invoke) from from. While a modal (either an
// in-window modal layer or a cross-window modal) is active, it runs only if it
// is handled inside the modal scope or bound to one of the modal's elements, so
// shortcuts, menu bars, and Agents cannot escape into blocked content or
// unrelated App-level handlers.
func (w *windowRuntime) dispatchIndirect(from *node, call ActionCall) error {
	if err := w.checkIndirect(from, call); err != nil {
		return err
	}
	return w.dispatch(from, call)
}

func (w *windowRuntime) checkIndirect(from *node, call ActionCall) error {
	name := call.actionName()
	if w.isModalBlocked() {
		return errModalBlocked{name}
	}
	crossModal := w.app.activeAppModal() != nil || w.modality != WindowModalityNone
	if w.presented == nil {
		if crossModal {
			return errModalBlocked{name}
		}
		return nil
	}
	scope := w.presented.modal
	if scope == nil && crossModal {
		scope = w.presented.root
	}
	if scope != nil && !w.modalExposes(scope, from, name, actionMetaOfCall(call)) {
		return errModalBlocked{name}
	}
	return nil
}

// errModalBlocked reports an indirect action withheld by a modal.
type errModalBlocked struct{ action string }

func (e errModalBlocked) Error() string {
	return "ui: action " + e.action + " is not available while a modal dialog is shown"
}

func (w *windowRuntime) modalExposes(m, from *node, name string, callMeta *actionMeta) bool {
	for n := from; n != nil; n = w.presented.parent(n) {
		for _, h := range n.handlers {
			if h.name == name && (callMeta == nil || h.meta == nil || h.meta == callMeta) {
				return w.presented.contains(m, n) || w.presented.boundInMeta(m, name, callMeta)
			}
		}
	}
	if h, ok := w.app.handlers[name]; ok && (callMeta == nil || h.meta == nil || h.meta == callMeta) {
		return w.presented.boundInMeta(m, name, callMeta)
	}
	return true // no handler: dispatch reports it
}

// Anchored layers are painted under the window root. Only their logical
// parent chain can establish membership in an interactive modal scope.
func (f *frame) boundInMeta(scope *node, name string, callMeta *actionMeta) bool {
	if boundInSubtree(scope, name, callMeta) {
		return true
	}
	for _, layer := range f.root.children {
		if layer.layer == nil {
			continue
		}
		for p := f.parent(layer); canExposeAction(p); p = f.parent(p) {
			if p == scope {
				if boundInSubtree(layer, name, callMeta) {
					return true
				}
				break
			}
		}
	}
	return false
}

func canExposeAction(n *node) bool {
	return n != nil && !n.isHidden() && !n.disabled && !n.isBusy() && (n.layer == nil || !n.layer.passThrough)
}

// boundIn reports whether an element in n's subtree triggers action name.
func boundIn(n *node, name string) bool {
	return boundInSubtree(n, name, nil)
}

func boundInSubtree(n *node, name string, callMeta *actionMeta) bool {
	if !canExposeAction(n) {
		return false
	}
	if n.action != nil && n.action.actionName() == name {
		if m := actionMetaOfCall(n.action); callMeta == nil || m == nil || m == callMeta {
			return true
		}
	}
	for _, c := range n.children {
		if c.layer == nil && boundInSubtree(c, name, callMeta) {
			return true
		}
	}
	return false
}

// rootElement is the dispatch origin when nothing has focus: the node of the
// root view's element (or the window node when empty).
func (w *windowRuntime) rootElement() *node {
	if w.presented == nil {
		return nil
	}
	if m := w.presented.modal; m != nil {
		return m
	}
	if r := w.presented.root; len(r.children) > 0 {
		return r.children[0]
	}
	return w.presented.root
}

func toKeyEvent(e platform.KeyEvent) KeyEvent {
	return KeyEvent{Key: KeyName(e.Key), Text: e.Text, Mods: Modifiers(e.Mods), Repeat: e.Repeat}
}

// keyRecorder returns the focused element or ancestor that records
// keystrokes (DivElement.RecordKeys), not past a modal, or nil.
func (w *windowRuntime) keyRecorder() *node {
	for n := w.focusedNode(); n != nil && !w.presented.blocked(n); n = w.presented.parent(n) {
		if n.recordKeys != nil && !n.disabled {
			return n
		}
	}
	return nil
}

// syncKeyCapture tells the platform whether a recorder has focus, so that
// it also delivers keys it would otherwise handle itself (macOS menu
// shortcuts).
func (w *windowRuntime) syncKeyCapture() {
	on := !w.isModalBlocked() && w.keyRecorder() != nil
	if on != w.keyCapture || (!on && w.modalGates&modalGateClearKeyCap != 0) {
		w.keyCapture = on
		w.modalGates &^= modalGateClearKeyCap
		w.plat.SetKeyCapture(on)
	}
}

// key handles a key press or release; it returns true when consumed.
func (w *windowRuntime) key(pe platform.KeyEvent) bool {
	if w.isClosingOrClosed() || w.presented == nil {
		return false
	}
	if w.isModalBlocked() {
		return true
	}
	if !w.canAcceptSyncInput() {
		return pe.Down
	}
	scope := w.enterInputDispatch(pe.Down)
	defer w.abortInputDispatch(scope)
	handled := w.keyBody(pe)
	w.finishInputDispatch(scope)
	return handled
}

func (w *windowRuntime) keyBody(pe platform.KeyEvent) bool {
	if w.isClosingOrClosed() || w.presented == nil {
		return false
	}
	if pe.Down {
		marks, ok := w.prepareDiscreteInput()
		w.lockInputAfterFlush()
		if !ok {
			return !w.isClosingOrClosed() && w.presented != nil && (w.hidden || w.frozenTrayPanel() || w.isModalBlocked())
		}
		defer w.markDiscreteInput(marks)
		w.metricKeyReclassify(pe)
	}
	if w.isModalBlocked() {
		return true
	}
	if !pe.Down {
		if fn := w.focusedNode(); fn != nil {
			if fwd := w.compositedHostForwarder(fn); fwd != nil {
				return fwd.HostKey(fn.id, pe)
			}
		}
		return false
	}
	e := toKeyEvent(pe)
	if !isModifierKey(e.Key) {
		seq := w.killSeq
		defer func() {
			if w.killSeq == seq {
				w.bumpKillSeq()
			}
		}()
	}
	if e.Key == KeyEscape && e.Mods == 0 {
		w.cancelTextClick()
	}
	fn := w.focusedNode()
	if w.composing && e.Mods == 0 && fn != nil &&
		(fn.kind == kindTextField || (fn.kind == kindWebView && w.hostIsComposited(platform.HostWebView))) {
		switch e.Key {
		case KeyEnter, KeyEscape, KeyUp, KeyDown, KeyPageUp, KeyPageDown:
			// The input method owns confirmation, cancellation and candidate
			// navigation before any menu, layer or scroll container sees the key.
			return true
		}
	}
	if rec := w.keyRecorder(); rec != nil {
		// Recording a shortcut: every key goes to the recorder, nothing
		// else sees it.
		if !e.Repeat && validKey(e.Key) {
			rec.recordKeys(w.nodeContext(rec), e.Keystroke())
			w.afterHandler(rec.owner, causeEvent, rec.id)
		}
		return true
	}
	// The grid owns F2 and Tab in cell interaction, even in a multiline
	// editor that would otherwise insert a tab. Escape reaches the child first.
	if (e.Key == KeyF2 && e.Mods == 0) || (e.Key == KeyTab && e.Mods&^ModShift == 0) {
		if cell := w.presented.gridCellOf(fn, w.presented.modal); cell != nil && (e.Key != KeyF2 || fn.list == nil || fn.list.grid == nil) {
			if e.Key == KeyF2 {
				w.setFocus(cell.attrs.collection.id, true)
			} else if e.Mods == ModShift {
				w.moveGridTab(cell, -1)
			} else {
				w.moveGridTab(cell, 1)
			}
			return true
		}
	}
	if fn != nil && fn.kind == kindWebView && fn.wv.spec.Mode == platform.HostLive && w.supportsHost(platform.HostWebView) {
		if webViewExitKey(e.Keystroke()) {
			delta := 1
			if e.Mods&ModShift != 0 {
				delta = -1
			}
			w.moveFocus(delta)
			return true
		}
		if e.Mods&(ModCmd|ModCtrl) == 0 {
			if fwd := w.compositedHostForwarder(fn); fwd != nil {
				if e.Key == KeyEscape && e.Mods == 0 {
					if w.interact.dnd != nil && w.interact.dnd.active {
						w.cancelDrag()
						return true
					}
					if w.escapeMenuBar() || w.dismissTopLayer() {
						return true
					}
				}
				return fwd.HostKey(fn.id, pe)
			}
			return false
		}
	}
	if e.Key == "escape" && e.Mods == 0 && w.interact.dnd != nil && !w.interact.dnd.external && w.interact.dnd.active {
		w.cancelDrag()
		return true
	}
	if e.Key == "escape" && e.Mods == 0 && (w.escapeSearch(fn) || w.escapeRangeCalendar(fn) || w.escapeMenuBar() || w.dismissTopLayer()) {
		return true
	}
	if fn != nil && fn.kind == kindTextField && !fn.disabled {
		if isEditor(fn) {
			// While composing, keys the input method let through (macOS
			// command chords, Edit menu actions) must not edit the text
			// under the composition.
			if !w.composing && w.editorKey(fn, e, pe.Command) {
				return true
			}
		} else if !w.composing && w.editKey(fn, e, pe.Command) {
			return true
		}
	}
	if fn != nil && w.selectableTextKey(fn, e) {
		return true
	}
	from := fn
	if from == nil {
		from = w.rootElement()
	}
	if (e.Key == "enter" || e.Key == "space") && e.Mods == 0 && fn != nil && fn.isBusy() &&
		fn.kind != kindTextField && (fn.role == RoleButton || fn.activatable() || fn.hasTextClick()) {
		return true
	}
	// The focused element and its ancestors first (as keydown bubbles in a
	// browser), then the application's key bindings.
	if w.bubbleKeyDown(from, e) {
		return true
	}
	if e.Key == KeyF10 && e.Mods == 0 && w.menuBarFocus != nil {
		// The application can bind F10 to an action in the content
		// which had focus before the menu bar received it.
		from = w.focusBeforeMenuBar()
		if from == nil {
			from = w.rootElement()
		}
	}
	// Skip both shortcut sources without consuming the key: the platform
	// delivers committed text only after an unhandled key press.
	editable := fn != nil && fn.kind == kindTextField && !fn.disabled && !fn.tf.readOnly
	if !editable || !editableTextInputKey(pe) {
		keys := e.Keystroke()
		for _, b := range w.app.bindings {
			if b.keys == keys && w.dispatchKeyAction(from, b.call) {
				return true
			}
		}
		for _, b := range w.app.menuBindings {
			if b.keys != keys {
				continue
			}
			if b.edit != MenuItemRoleNone {
				if w.runEditMenuRole(b.edit) {
					return true
				}
			} else if w.dispatchKeyAction(from, b.call) {
				return true
			}
		}
	}
	switch {
	case e.Key == KeyTab && e.Mods&^ModShift == 0,
		e.Key == KeyTab && e.Mods&^ModShift == ModCtrl:
		w.leaveMenuBar()
		delta := 1
		if e.Mods&ModShift != 0 {
			delta = -1
		}
		w.moveFocus(delta)
		return true
	case e.Key == KeyF10 && e.Mods == 0:
		return !e.Repeat && w.toggleMenuBarFromKey(true)
	case e.Key == "alt" && e.Mods == 0 && !e.Repeat:
		// Backends deliver an isolated Alt gesture as a bare key press.
		return w.toggleMenuBarFromKey(false)
	case (e.Key == "enter" || e.Key == "space") && e.Mods == 0 && fn != nil && fn.keyActivatable():
		if fn.hasTextClick() {
			w.press(fn)
		} else if !w.dismissForActivation(fn) {
			w.activate(fn)
		}
		return true
	case e.Key == "escape" && e.Mods == 0 && w.trayPanel != nil:
		w.trayPanel.tray.ClosePanel()
		return true
	case e.Key == "escape" && fn != nil && fn.kind != kindWebView:
		w.setFocus("", false)
		return true
	case fn != nil && ((e.Key == "f10" && e.Mods == ModShift) || (e.Key == "menu" && e.Mods == 0)):
		return w.openContextMenu(fn)
	case e.Mods == 0 && fn != nil && !fn.disabled && fn.kind != kindTextField && fn.kind != kindWebView && w.rovingArrow(fn, e.Key):
		return true
	case e.Mods == 0 && fn != nil && fn.kind != kindTextField && fn.kind != kindWebView:
		return w.keyScroll(fn, e.Key)
	}
	if fwd := w.compositedHostForwarder(fn); fwd != nil {
		return fwd.HostKey(fn.id, pe)
	}
	return false
}

func (w *windowRuntime) dispatchKeyAction(from *node, call ActionCall) bool {
	err := w.dispatchIndirect(from, call)
	if err != nil {
		var nh ErrNoHandler
		var mb errModalBlocked
		if errors.As(err, &nh) || errors.As(err, &mb) {
			return false
		}
		w.app.reportError(err)
	}
	return true
}

// findContextMenu returns the first node in n's subtree with an explicit or
// widget context menu, ignoring fallback selectable-text menus.
func findContextMenu(n *node) *node {
	if n.isHidden() {
		return nil
	}
	if n.hasContextMenu() {
		return n
	}
	for _, c := range n.children {
		if m := findContextMenu(c); m != nil {
			return m
		}
	}
	return nil
}

// openContextMenu runs the context menu handler of n or its nearest
// ancestor with one, at n's center (keyboard, Agents).
func (f *frame) contextMenuTarget(n *node) (target, anchor *node, ok bool) {
	if row := menuRow(n); row != nil {
		if m := findContextMenu(row); m != nil {
			n = m
		}
	}
	if n.menuOpener == menuOpenerTabList {
		for _, tab := range n.children {
			if tab.selected && !tab.isHidden() && tab.hasContextMenu() {
				n = tab
				break
			}
		}
	}
	var fallback *node
	// Not past a modal: its ancestors are the content behind the dialog.
	for m := n; m != nil && !f.blocked(m); m = f.parent(m) {
		if m.menuOpener == menuOpenerBlockedTab {
			return nil, nil, true
		}
		if m.hasContextMenu() {
			return m, n, true
		}
		if fallback == nil && m.hasBuiltinSelectableMenu() {
			fallback = m
		}
	}
	return fallback, n, fallback != nil
}

func (w *windowRuntime) openContextMenu(n *node) bool {
	target, anchor, ok := w.presented.contextMenuTarget(n)
	if !ok || target == nil {
		return ok
	}
	p := w.presented.windowBounds(anchor).Center()
	if target.hasContextMenu() {
		w.dismissFrom(target) // a new menu closes other popups (D057)
		w.menuByKey = true
		target.onContextMenu(w.nodeContext(target), p.X, p.Y)
		w.menuByKey = false
		w.afterHandler(target.owner, causeEvent, target.id)
		return true
	}
	w.openSelectableTextMenu(target, p, true)
	return true
}

// menuRow returns the row of selectable List n whose menu the keyboard
// opens: the selected row or, with Selection, the row the keyboard is on.
func menuRow(n *node) *node {
	l := n.list
	if l == nil || !l.selectable {
		return nil
	}
	for _, c := range n.children {
		for _, row := range c.children {
			if l.multi == nil && row.selected {
				return row
			}
			if a := row.attrs; l.multi != nil && a != nil && a.row && a.index == l.cursorRow {
				return row
			}
		}
	}
	return nil
}

// selectableTextKey handles mod-a (select all) and mod-c (copy when a
// selection exists) on a selectable text node.
func (w *windowRuntime) selectableTextKey(fn *node, e KeyEvent) bool {
	if !fn.selectable || e.Mods != modKey() {
		return false
	}
	// mod-c copies a selection; without one it falls through so key
	// bindings (for example an app-level copy action) still work.
	sel := w.textSelection(fn)
	switch {
	case e.Key == "a":
		w.cancelTextClick()
		w.setSelectionOwner(fn.id)
		sel.selectAll()
		w.markDirty()
		return true
	case e.Key == "c" && sel.hasSelection():
		w.app.writeClipboardText(sel.selected())
		return true
	}
	return false
}

// bubbleKeyDown offers e to the OnKeyDown handlers of from and its
// ancestors, nearest first, and reports whether one handled it. Not past a
// modal: its ancestors are the content behind the dialog.
func (w *windowRuntime) bubbleKeyDown(from *node, e KeyEvent) bool {
	for n := from; n != nil && !w.presented.blocked(n); n = w.presented.parent(n) {
		if n.onKeyDown != nil && !n.disabled && n.onKeyDown(w.targetContext(n.owner, from), e) {
			w.afterHandler(n.owner, causeEvent, n.id)
			return true
		}
	}
	return false
}
