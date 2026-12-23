//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"github.com/linuxsong/ambi/internal/platform"
)

// WebKitContextMenuAction constants (wpe/WebKitContextMenuActions.h).
const (
	webkitContextMenuActionNoAction                 uint32 = 0
	webkitContextMenuActionOpenLink                 uint32 = 1
	webkitContextMenuActionOpenLinkInNewWindow      uint32 = 2
	webkitContextMenuActionCopyLinkToClipboard      uint32 = 4
	webkitContextMenuActionGoBack                   uint32 = 9
	webkitContextMenuActionGoForward                uint32 = 10
	webkitContextMenuActionStop                     uint32 = 11
	webkitContextMenuActionReload                   uint32 = 12
	webkitContextMenuActionCopy                     uint32 = 13
	webkitContextMenuActionCut                      uint32 = 14
	webkitContextMenuActionPaste                    uint32 = 15
	webkitContextMenuActionCopyVideoLinkToClipboard uint32 = 29
	webkitContextMenuActionCopyAudioLinkToClipboard uint32 = 30
)

// WebKitRectangle matches struct _WebKitRectangle (4 x gint).
type WebKitRectangle struct {
	X, Y, Width, Height int32
}

type pendingOptionMenu struct {
	reqID   uint64
	obj     uintptr // retained WebKitOptionMenu*
	indices []uint32
}

func (pm *pendingOptionMenu) close(rt *Runtime) {
	if pm == nil || pm.obj == 0 || rt == nil {
		return
	}
	obj := pm.obj
	pm.obj = 0
	var hasPanic bool
	var firstPanic any
	if rt.webkitOptionMenuClose != nil {
		runProtected(&hasPanic, &firstPanic, func() { rt.webkitOptionMenuClose(obj) })
	}
	if rt.gObjectUnref != nil {
		runProtected(&hasPanic, &firstPanic, func() { rt.gObjectUnref(obj) })
	}
	if hasPanic {
		panic(firstPanic)
	}
}

type contextMenuActionEntry struct {
	gaction  uintptr // retained GAction* (may be 0)
	target   uintptr // retained GVariant* (may be 0)
	stock    uint32
	disabled bool
}

type pendingContextMenu struct {
	reqID    uint64
	obj      uintptr // retained WebKitContextMenu*
	actions  map[uint32]contextMenuActionEntry
	linkURI  string
	imageURI string
	mediaURI string
}

func (p *pendingContextMenu) close(rt *Runtime) {
	if p == nil || rt == nil {
		return
	}
	actions := p.actions
	p.actions = nil
	obj := p.obj
	p.obj = 0
	var hasPanic bool
	var firstPanic any
	for _, a := range actions {
		if a.target != 0 && rt.gVariantUnref != nil {
			runProtected(&hasPanic, &firstPanic, func() { rt.gVariantUnref(a.target) })
		}
		if a.gaction != 0 && rt.gObjectUnref != nil {
			runProtected(&hasPanic, &firstPanic, func() { rt.gObjectUnref(a.gaction) })
		}
	}
	if obj != 0 && rt.gObjectUnref != nil {
		runProtected(&hasPanic, &firstPanic, func() { rt.gObjectUnref(obj) })
	}
	if hasPanic {
		panic(firstPanic)
	}
}

// cleanMenuMnemonic is a package-local alias for CleanMenuMnemonic.
func cleanMenuMnemonic(s string) string { return CleanMenuMnemonic(s) }

func (h *webViewHost) allocRequestID() uint64 {
	h.nextRequest++
	return h.nextRequest
}

func (h *webViewHost) closeOptionMenu() {
	if h.optMenu == nil {
		return
	}
	pm := h.optMenu
	h.optMenu = nil
	pm.close(h.rt)
}

func (h *webViewHost) closeContextMenu() {
	if h.ctxMenu == nil {
		return
	}
	pm := h.ctxMenu
	h.ctxMenu = nil
	pm.close(h.rt)
}

func (h *webViewHost) closePopups() {
	var hasPanic bool
	var firstPanic any
	runProtected(&hasPanic, &firstPanic, h.closeOptionMenu)
	runProtected(&hasPanic, &firstPanic, h.closeContextMenu)
	if hasPanic {
		panic(firstPanic)
	}
}

func (h *webViewHost) onOptionMenu(menu, rectPtr uintptr) bool {
	rt := h.rt
	if h.destroyed || menu == 0 || rt == nil ||
		rt.webkitOptionMenuGetNItems == nil || rt.webkitOptionMenuGetItem == nil ||
		rt.webkitOptionMenuItemGetLabel == nil || rt.webkitOptionMenuItemIsGroupLabel == nil ||
		rt.webkitOptionMenuItemIsEnabled == nil || rt.webkitOptionMenuItemIsSelected == nil ||
		rt.gObjectRef == nil {
		return false
	}
	lease := h.enterNative()
	defer lease.leave()

	h.closePopups()
	if h.destroyed {
		return false
	}

	n := int(rt.webkitOptionMenuGetNItems(menu))
	if n <= 0 || h.destroyed {
		return false
	}
	capHint := min(n, 64)
	items := make([]platform.WebViewOptionItem, 0, capHint)
	indices := make([]uint32, 0, capHint)
	for i := 0; i < n; i++ {
		if h.destroyed {
			return false
		}
		item := rt.webkitOptionMenuGetItem(menu, uint32(i))
		if item == 0 {
			continue
		}
		indices = append(indices, uint32(i))
		items = append(items, platform.WebViewOptionItem{
			Label:    goString(rt.webkitOptionMenuItemGetLabel(item)),
			Group:    rt.webkitOptionMenuItemIsGroupLabel(item) != 0,
			Disabled: rt.webkitOptionMenuItemIsEnabled(item) == 0,
			Selected: rt.webkitOptionMenuItemIsSelected(item) != 0,
		})
	}
	if len(items) == 0 || h.destroyed {
		return false
	}

	var anchor platform.Rect
	if rectPtr != 0 {
		r := *(*WebKitRectangle)(cPtr(rectPtr))
		anchor = platform.Rect{
			X: float32(r.X),
			Y: float32(r.Y),
			W: float32(r.Width),
			H: float32(r.Height),
		}
	}

	rt.gObjectRef(menu)
	reqID := h.allocRequestID()
	h.optMenu = &pendingOptionMenu{
		reqID:   reqID,
		obj:     menu,
		indices: indices,
	}
	h.postEvent(platform.WebViewEvent{
		Kind:  platform.WebViewEventOptionMenu,
		ReqID: reqID,
		OptionMenu: &platform.WebViewOptionMenu{
			Anchor: anchor,
			Items:  items,
		},
	})
	return true
}

func (h *webViewHost) selectOptionMenu(reqID uint64, ok bool, index int) {
	if h.destroyed || h.optMenu == nil || h.optMenu.reqID != reqID {
		return
	}
	lease := h.enterNative()
	defer lease.leave()

	pm := h.optMenu
	h.optMenu = nil
	if pm.obj == 0 || h.rt == nil {
		return
	}
	defer pm.close(h.rt)
	if ok && index >= 0 && index < len(pm.indices) && h.rt.webkitOptionMenuActivateItem != nil {
		h.rt.webkitOptionMenuActivateItem(pm.obj, pm.indices[index])
	}
}

func (h *webViewHost) onContextMenu(menu, hitTest uintptr) bool {
	rt := h.rt
	if h.destroyed || menu == 0 || rt == nil || rt.gObjectRef == nil {
		return true
	}
	lease := h.enterNative()
	defer lease.leave()

	h.closePopups()
	if h.destroyed {
		return true
	}

	x, y := float32(h.lastX), float32(h.lastY)
	var px, py int32
	if rt.webkitContextMenuGetPosition != nil && rt.webkitContextMenuGetPosition(menu, &px, &py) != 0 {
		x, y = float32(px), float32(py)
	}
	if h.destroyed {
		return true
	}

	var linkURI, imageURI, mediaURI string
	if hitTest != 0 {
		if rt.webkitHitTestResultContextIsLink != nil && rt.webkitHitTestResultGetLinkURI != nil &&
			rt.webkitHitTestResultContextIsLink(hitTest) != 0 {
			linkURI = goString(rt.webkitHitTestResultGetLinkURI(hitTest))
		}
		if rt.webkitHitTestResultContextIsImage != nil && rt.webkitHitTestResultGetImageURI != nil &&
			rt.webkitHitTestResultContextIsImage(hitTest) != 0 {
			imageURI = goString(rt.webkitHitTestResultGetImageURI(hitTest))
		}
		if rt.webkitHitTestResultContextIsMedia != nil && rt.webkitHitTestResultGetMediaURI != nil &&
			rt.webkitHitTestResultContextIsMedia(hitTest) != 0 {
			mediaURI = goString(rt.webkitHitTestResultGetMediaURI(hitTest))
		}
	}
	if h.destroyed {
		return true
	}

	actions := make(map[uint32]contextMenuActionEntry)
	visited := make(map[uintptr]bool)
	items := h.collectContextMenuItems(menu, actions, visited, 0, "", false)
	if h.destroyed || len(items) == 0 {
		(&pendingContextMenu{actions: actions}).close(rt)
		return true
	}

	rt.gObjectRef(menu)
	reqID := h.allocRequestID()
	h.ctxMenu = &pendingContextMenu{
		reqID:    reqID,
		obj:      menu,
		actions:  actions,
		linkURI:  linkURI,
		imageURI: imageURI,
		mediaURI: mediaURI,
	}
	h.postEvent(platform.WebViewEvent{
		Kind:  platform.WebViewEventContextMenu,
		ReqID: reqID,
		ContextMenu: &platform.WebViewContextMenu{
			X:     x,
			Y:     y,
			Items: items,
		},
	})
	return true
}

const maxContextMenuDepth = 8

func (h *webViewHost) collectContextMenuItems(menu uintptr, actions map[uint32]contextMenuActionEntry, visited map[uintptr]bool, depth int, prefix string, parentDisabled bool) []platform.WebViewContextMenuItem {
	rt := h.rt
	if menu == 0 || rt == nil || depth >= maxContextMenuDepth || visited[menu] ||
		rt.webkitContextMenuGetNItems == nil || rt.webkitContextMenuGetItemAtPosition == nil ||
		rt.webkitContextMenuItemIsSeparator == nil || rt.webkitContextMenuItemGetTitle == nil {
		return nil
	}
	visited[menu] = true
	defer delete(visited, menu)

	n := int(rt.webkitContextMenuGetNItems(menu))
	if n <= 0 {
		return nil
	}
	out := make([]platform.WebViewContextMenuItem, 0, min(n, 64))
	for i := 0; i < n; i++ {
		item := rt.webkitContextMenuGetItemAtPosition(menu, uint32(i))
		if item == 0 {
			continue
		}
		if rt.webkitContextMenuItemIsSeparator(item) != 0 {
			if len(out) > 0 && !out[len(out)-1].Separator {
				out = append(out, platform.WebViewContextMenuItem{Separator: true})
			}
			continue
		}
		label := prefix + cleanMenuMnemonic(goString(rt.webkitContextMenuItemGetTitle(item)))
		var gact, target uintptr
		if rt.webkitContextMenuItemGetGAction != nil {
			gact = rt.webkitContextMenuItemGetGAction(item)
		}
		disabled := parentDisabled || (gact != 0 && rt.gActionGetEnabled != nil && rt.gActionGetEnabled(gact) == 0)
		if rt.webkitContextMenuItemGetSubmenu != nil {
			if sub := rt.webkitContextMenuItemGetSubmenu(item); sub != 0 {
				// The UI opens one submenu. Keep that level and fold deeper
				// groups into leaf labels without changing the action bindings.
				path := ""
				if depth > 0 {
					path = label + " / "
				}
				subItems := h.collectContextMenuItems(sub, actions, visited, depth+1, path, disabled)
				if depth > 0 {
					out = append(out, subItems...)
				} else if len(subItems) > 0 {
					out = append(out, platform.WebViewContextMenuItem{
						Label: label, Disabled: disabled, Submenu: subItems,
					})
				}
				continue
			}
		}
		var stock uint32
		if rt.webkitContextMenuItemGetStockAction != nil {
			stock = rt.webkitContextMenuItemGetStockAction(item)
		}
		if rt.webkitContextMenuItemGetGActionTarget != nil {
			target = rt.webkitContextMenuItemGetGActionTarget(item)
		}

		checked := false
		if gact != 0 {
			if rt.gActionGetState != nil && rt.gVariantGetTypeString != nil && rt.gVariantGetBoolean != nil && rt.gVariantUnref != nil {
				if state := rt.gActionGetState(gact); state != 0 {
					if goString(rt.gVariantGetTypeString(state)) == "b" {
						checked = rt.gVariantGetBoolean(state) != 0
					}
					rt.gVariantUnref(state)
				}
			}
			if rt.gObjectRef != nil {
				rt.gObjectRef(gact)
			} else {
				gact = 0
			}
		}
		if target != 0 && rt.gVariantRef != nil {
			rt.gVariantRef(target)
		} else {
			target = 0
		}

		id := uint32(len(actions)) + 1
		actions[id] = contextMenuActionEntry{
			gaction:  gact,
			target:   target,
			stock:    stock,
			disabled: disabled,
		}
		out = append(out, platform.WebViewContextMenuItem{
			Action:   id,
			Label:    label,
			Disabled: disabled,
			Checked:  checked,
		})
	}
	for len(out) > 0 && out[len(out)-1].Separator {
		out = out[:len(out)-1]
	}
	return out
}

func (h *webViewHost) activateContextMenu(reqID uint64, ok bool, actionID uint32) {
	if h.destroyed || h.ctxMenu == nil || h.ctxMenu.reqID != reqID {
		return
	}
	lease := h.enterNative()
	defer lease.leave()

	pm := h.ctxMenu
	h.ctxMenu = nil
	defer pm.close(h.rt)

	if !ok || !h.nativeViewReady() {
		return
	}
	act, found := pm.actions[actionID]
	if !found || act.disabled {
		return
	}
	rt := h.rt
	switch act.stock {
	case webkitContextMenuActionGoBack:
		if rt.webkitWebViewGoBack != nil {
			rt.webkitWebViewGoBack(h.wv)
		}
		return
	case webkitContextMenuActionGoForward:
		if rt.webkitWebViewGoForward != nil {
			rt.webkitWebViewGoForward(h.wv)
		}
		return
	case webkitContextMenuActionStop:
		if rt.webkitWebViewStopLoading != nil {
			rt.webkitWebViewStopLoading(h.wv)
		}
		return
	case webkitContextMenuActionReload:
		_ = h.reload()
		return
	case webkitContextMenuActionCopy:
		if rt.webkitWebViewExecEditingCommand != nil {
			rt.webkitWebViewExecEditingCommand(h.wv, "Copy")
		}
		return
	case webkitContextMenuActionCut:
		if rt.webkitWebViewExecEditingCommand != nil {
			rt.webkitWebViewExecEditingCommand(h.wv, "Cut")
		}
		return
	case webkitContextMenuActionPaste:
		h.mgr.syncExternalClipboardToWPE()
		if h.nativeViewReady() && rt.webkitWebViewExecEditingCommand != nil {
			rt.webkitWebViewExecEditingCommand(h.wv, "Paste")
		}
		return
	case webkitContextMenuActionCopyLinkToClipboard:
		if pm.linkURI != "" {
			h.mgr.writeClipboardText(pm.linkURI)
			return
		}
	case webkitContextMenuActionCopyVideoLinkToClipboard, webkitContextMenuActionCopyAudioLinkToClipboard:
		if pm.mediaURI != "" {
			h.mgr.writeClipboardText(pm.mediaURI)
			return
		}
	case webkitContextMenuActionOpenLink:
		if pm.linkURI != "" {
			_ = h.navigate(pm.linkURI)
			return
		}
	case webkitContextMenuActionOpenLinkInNewWindow:
		if pm.linkURI != "" {
			h.emitNewWindow(pm.linkURI)
			return
		}
	}
	if act.gaction != 0 && rt.gActionActivate != nil {
		rt.gActionActivate(act.gaction, act.target)
	}
}
