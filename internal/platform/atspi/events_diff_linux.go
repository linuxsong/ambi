//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"slices"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"
)

type signalKind uint8

const (
	sigCacheReady signalKind = iota
	sigCacheAdd
	sigCacheRemove
	sigEvent
	sigAnnouncement
	sigSnapshotBarrier
)

type busSignal struct {
	kind      signalKind
	winID     uint64
	cancelGen uint64
	path      dbus.ObjectPath
	iface     string
	member    string
	cacheItem cacheItem
	cacheRef  objectRef
	detail    string
	detail1   int32
	detail2   int32
	anyData   dbus.Variant
	snap      *busSnapshot
}

var (
	emptyEventProps = map[string]dbus.Variant{}
	zeroEventVar    = dbus.MakeVariant(int32(0))
	emptyStrVar     = dbus.MakeVariant("")
	bulletEventVar  = dbus.MakeVariant(passwordBullet)
)

// stateWireNames maps AT-SPI2 AtspiStateType indices to their D-Bus event
// detail strings (at-spi2-core event naming convention).
var stateWireNames = [StateLastDefined]string{
	StateActive:                 "active",
	StateArmed:                  "armed",
	StateBusy:                   "busy",
	StateChecked:                "checked",
	StateCollapsed:              "collapsed",
	StateDefunct:                "defunct",
	StateEditable:               "editable",
	StateEnabled:                "enabled",
	StateExpandable:             "expandable",
	StateExpanded:               "expanded",
	StateFocusable:              "focusable",
	StateFocused:                "focused",
	StateHasTooltip:             "has-tooltip",
	StateHorizontal:             "horizontal",
	StateIconified:              "iconified",
	StateModal:                  "modal",
	StateMultiLine:              "multi-line",
	StateMultiselectable:        "multiselectable",
	StateOpaque:                 "opaque",
	StatePressed:                "pressed",
	StateResizable:              "resizable",
	StateSelectable:             "selectable",
	StateSelected:               "selected",
	StateSensitive:              "sensitive",
	StateShowing:                "showing",
	StateSingleLine:             "single-line",
	StateStale:                  "stale",
	StateTransient:              "transient",
	StateVertical:               "vertical",
	StateVisible:                "visible",
	StateManagesDescendants:     "manages-descendants",
	StateIndeterminate:          "indeterminate",
	StateRequired:               "required",
	StateTruncated:              "truncated",
	StateAnimated:               "animated",
	StateInvalidEntry:           "invalid-entry",
	StateSupportsAutocompletion: "supports-autocompletion",
	StateSelectableText:         "selectable-text",
	StateIsDefault:              "is-default",
	StateVisited:                "visited",
	StateCheckable:              "checkable",
	StateHasPopup:               "has-popup",
	StateReadOnly:               "read-only",
}

func makeObjectEvent(path dbus.ObjectPath, member, detail string, detail1, detail2 int32, anyData dbus.Variant) busSignal {
	return busSignal{
		kind:    sigEvent,
		path:    path,
		iface:   eventObjectIface,
		member:  member,
		detail:  detail,
		detail1: detail1,
		detail2: detail2,
		anyData: anyData,
	}
}

func makeWindowEvent(path dbus.ObjectPath, member string) busSignal {
	return busSignal{
		kind:    sigEvent,
		path:    path,
		iface:   eventWindowIface,
		member:  member,
		detail:  "",
		anyData: emptyStrVar,
	}
}

func makeAnnouncementSignal(winID uint64, path dbus.ObjectPath, message string, assertive bool) busSignal {
	politeness := int32(LivePolite)
	if assertive {
		politeness = int32(LiveAssertive)
	}
	sig := makeObjectEvent(path, "Announcement", "", politeness, 0, dbus.MakeVariant(message))
	sig.kind = sigAnnouncement
	sig.winID = winID
	return sig
}

func makeCacheAddSignal(item cacheItem) busSignal {
	return busSignal{
		kind:      sigCacheAdd,
		path:      cachePath,
		iface:     cacheIface,
		member:    "AddAccessible",
		cacheItem: item,
	}
}

func makeCacheRemoveSignal(ref objectRef) busSignal {
	return busSignal{
		kind:     sigCacheRemove,
		path:     cachePath,
		iface:    cacheIface,
		member:   "RemoveAccessible",
		cacheRef: ref,
	}
}

func nodeHasState(states [2]uint32, s State) bool {
	if s == 0 || s >= StateLastDefined {
		return false
	}
	return (states[s/32] & (1 << (s % 32))) != 0
}

type nodeDiffPair struct {
	ws   *winSnapshot
	prev *pubNode
	cur  *pubNode
}

type newNodeEntry struct {
	ws   *winSnapshot
	node *pubNode
}

// diffBusSnapshots computes the strictly ordered AT-SPI2 Cache and Event
// signal stream transitioning from prev to cur:
//  1. Window.Deactivate & removals (ChildrenChanged:remove, Cache.RemoveAccessible)
//  2. Additions (Cache.AddAccessible, ChildrenChanged:add)
//  3. Window.Activate
//  4. PropertyChange & StateChanged (cleared before set; focused before text)
//  5. ActiveDescendantChanged & SelectionChanged
//  6. TextChanged (passwords masked as single bullet, detail2=1)
//  7. TextCaretMoved
//  8. TextSelectionChanged
//
// Callers append phase 9 (Announcement) from the ordered event queue.
// AddAccessible is emitted exclusively for newly introduced (winEpoch, nodeID)
// pairs; existing nodes only emit Event.Object.* / Event.Window.* signals.
func diffBusSnapshots(busName string, prev, cur *busSnapshot) []busSignal {
	var out []busSignal
	var pairs []nodeDiffPair
	var added []newNodeEntry

	// Phase 1: Window.Deactivate, removed windows/nodes, and reparent/reorder removes.
	emitWindowDeactivates(&out, prev, cur)
	emitWindowRemovals(&out, busName, prev, cur)
	emitExistingNodeRemovals(&out, busName, prev, cur)

	// Collect matched existing nodes and newly introduced nodes in window order.
	if cur != nil {
		for _, ep := range cur.rootEpochs {
			curWS := cur.windows[ep]
			if curWS == nil || curWS.rootID == 0 {
				continue
			}
			var prevWS *winSnapshot
			if prev != nil {
				if pws := prev.windows[ep]; pws != nil && pws.rootID != 0 {
					prevWS = pws
				}
			}
			if prevWS == curWS {
				continue
			}
			collectWindowDiff(curWS, prevWS, curWS.rootID, &pairs, &added)
		}
	}

	// Phase 2: Cache.AddAccessible (parent-before-child) & ChildrenChanged:add.
	emitAdditions(&out, busName, prev, cur, added)
	emitExistingChildAdds(&out, busName, prev, cur)

	// Phase 3: Window.Activate.
	emitWindowActivates(&out, prev, cur)

	// Phase 4: PropertyChange and StateChanged (cleared before set; newly added
	// focused nodes emit focused=1 before phases 7-8).
	emitPropertyAndStateChanges(&out, busName, pairs, added)

	// Phase 5: ActiveDescendantChanged and SelectionChanged.
	emitActiveDescendantAndSelectionChanges(&out, busName, pairs, added)

	// Phase 6: TextChanged.
	emitTextChanges(&out, pairs)

	// Phase 7: TextCaretMoved.
	emitTextCaretChanges(&out, pairs, added)

	// Phase 8: TextSelectionChanged.
	emitTextSelectionChanges(&out, pairs, added)

	return out
}

func publishedWin(snap *busSnapshot, ep uint64) *winSnapshot {
	if snap == nil {
		return nil
	}
	ws := snap.windows[ep]
	if ws == nil || ws.rootID == 0 {
		return nil
	}
	return ws
}

func emitWindowDeactivates(out *[]busSignal, prev, cur *busSnapshot) {
	if prev == nil {
		return
	}
	for _, ep := range prev.rootEpochs {
		pws := publishedWin(prev, ep)
		if pws == nil || !pws.windowActive {
			continue
		}
		cws := publishedWin(cur, ep)
		if cws == nil || cws.rootID != pws.rootID || !cws.windowActive {
			*out = append(*out, makeWindowEvent(formatNodePath(ep, pws.rootID), "Deactivate"))
		}
	}
}

func emitWindowActivates(out *[]busSignal, prev, cur *busSnapshot) {
	if cur == nil {
		return
	}
	for _, ep := range cur.rootEpochs {
		cws := publishedWin(cur, ep)
		if cws == nil || !cws.windowActive {
			continue
		}
		pws := publishedWin(prev, ep)
		if pws == nil || pws.rootID != cws.rootID || !pws.windowActive {
			*out = append(*out, makeWindowEvent(formatNodePath(ep, cws.rootID), "Activate"))
		}
	}
}

func emitWindowRemovals(out *[]busSignal, busName string, prev, cur *busSnapshot) {
	if prev == nil {
		return
	}
	for idx, ep := range slices.Backward(prev.rootEpochs) {
		pws := publishedWin(prev, ep)
		if pws == nil {
			continue
		}
		cws := publishedWin(cur, ep)
		if cws != nil && cws.rootID == pws.rootID {
			continue
		}
		rootRef := objectRef{Name: busName, Path: formatNodePath(ep, pws.rootID)}
		*out = append(*out, makeObjectEvent(appRootPath, "ChildrenChanged", "remove", int32(idx), 0, dbus.MakeVariant(rootRef)))
		emitSubtreeRemove(out, busName, pws, pws.rootID)
	}
}

func emitSubtreeRemove(out *[]busSignal, busName string, ws *winSnapshot, nodeID uint64) {
	node := ws.nodes[nodeID]
	if node == nil {
		return
	}
	for _, cid := range slices.Backward(node.children) {
		emitSubtreeRemove(out, busName, ws, cid)
	}
	*out = append(*out, makeCacheRemoveSignal(objectRef{Name: busName, Path: formatNodePath(ws.winEpoch, nodeID)}))
}

func emitExistingNodeRemovals(out *[]busSignal, busName string, prev, cur *busSnapshot) {
	if prev == nil {
		return
	}
	var postOrder []*pubNode
	for _, ep := range prev.rootEpochs {
		pws := publishedWin(prev, ep)
		cws := publishedWin(cur, ep)
		if pws == nil || cws == nil || pws == cws || pws.rootID != cws.rootID {
			continue
		}
		postOrder = postOrder[:0]
		collectPostOrder(pws, pws.rootID, &postOrder)
		// First emit ChildrenChanged:remove on every surviving parent node whose
		// child list detached, removed, or reordered a child.
		for _, pNode := range postOrder {
			cNode := cws.nodes[pNode.id]
			if cNode == nil || pNode == cNode || slices.Equal(pNode.children, cNode.children) {
				continue
			}
			reordered := hasReorderedCommonChildren(pNode, cNode, pNode.id, cws)
			for i, cid := range slices.Backward(pNode.children) {
				cChild := cws.nodes[cid]
				if cChild != nil && cChild.parentID == pNode.id && !reordered[cid] {
					continue
				}
				childRef := objectRef{Name: busName, Path: formatNodePath(ep, cid)}
				*out = append(*out, makeObjectEvent(formatNodePath(ep, pNode.id), "ChildrenChanged", "remove", int32(i), 0, dbus.MakeVariant(childRef)))
			}
		}
		// Then emit Cache.RemoveAccessible strictly child-before-parent for every
		// node that no longer exists in cws, regardless of ancestor reparenting.
		for _, pNode := range postOrder {
			if cws.nodes[pNode.id] != nil {
				continue
			}
			*out = append(*out, makeCacheRemoveSignal(objectRef{Name: busName, Path: formatNodePath(ep, pNode.id)}))
		}
	}
}

func collectPostOrder(ws *winSnapshot, nodeID uint64, out *[]*pubNode) {
	node := ws.nodes[nodeID]
	if node == nil {
		return
	}
	for _, cid := range node.children {
		collectPostOrder(ws, cid, out)
	}
	*out = append(*out, node)
}

func hasReorderedCommonChildren(pNode, cNode *pubNode, parentID uint64, cws *winSnapshot) map[uint64]bool {
	if pNode == nil || cNode == nil || len(pNode.children) <= 1 || len(cNode.children) <= 1 {
		return nil
	}
	var commonPrev []uint64
	curPos := make(map[uint64]int, len(cNode.children))
	for i, cid := range cNode.children {
		if cn := cws.nodes[cid]; cn != nil && cn.parentID == parentID {
			curPos[cid] = i
		}
	}
	for _, cid := range pNode.children {
		if _, ok := curPos[cid]; ok {
			commonPrev = append(commonPrev, cid)
		}
	}
	if len(commonPrev) <= 1 {
		return nil
	}
	inOrder := true
	for i := 1; i < len(commonPrev); i++ {
		if curPos[commonPrev[i]] < curPos[commonPrev[i-1]] {
			inOrder = false
			break
		}
	}
	if inOrder {
		return nil
	}
	// Mark every common child that moved relative to its predecessor so
	// remove/add restores the exact target order.
	moved := make(map[uint64]bool, len(commonPrev))
	maxSeen := -1
	for _, cid := range commonPrev {
		pos := curPos[cid]
		if pos < maxSeen {
			moved[cid] = true
			continue
		}
		maxSeen = pos
	}
	return moved
}

func collectWindowDiff(cws, pws *winSnapshot, nodeID uint64, pairs *[]nodeDiffPair, added *[]newNodeEntry) {
	cNode := cws.nodes[nodeID]
	if cNode == nil {
		return
	}
	var pNode *pubNode
	if pws != nil && pws.rootID == cws.rootID {
		pNode = pws.nodes[nodeID]
	}
	if pNode == nil {
		*added = append(*added, newNodeEntry{ws: cws, node: cNode})
	} else if pNode != cNode {
		*pairs = append(*pairs, nodeDiffPair{ws: cws, prev: pNode, cur: cNode})
	}
	// Do not prune when pNode == cNode: refreshTextSnapshots clones only modified
	// leaf nodes without cloning ancestor pointers.
	for _, cid := range cNode.children {
		collectWindowDiff(cws, pws, cid, pairs, added)
	}
}

func emitAdditions(out *[]busSignal, busName string, prev, cur *busSnapshot, added []newNodeEntry) {
	if cur == nil || len(added) == 0 {
		return
	}
	// Cache.AddAccessible strictly carries only newly introduced nodes in
	// parent-before-child order.
	for _, entry := range added {
		*out = append(*out, makeCacheAddSignal(nodeCacheItem(busName, cur, entry.ws, entry.node)))
	}
	for idx, ep := range cur.rootEpochs {
		cws := publishedWin(cur, ep)
		if cws == nil {
			continue
		}
		pws := publishedWin(prev, ep)
		if pws != nil && pws.rootID == cws.rootID {
			continue
		}
		rootRef := objectRef{Name: busName, Path: formatNodePath(ep, cws.rootID)}
		*out = append(*out, makeObjectEvent(appRootPath, "ChildrenChanged", "add", int32(idx), 0, dbus.MakeVariant(rootRef)))
	}
}

func emitExistingChildAdds(out *[]busSignal, busName string, prev, cur *busSnapshot) {
	if cur == nil {
		return
	}
	for _, ep := range cur.rootEpochs {
		cws := publishedWin(cur, ep)
		pws := publishedWin(prev, ep)
		if cws == nil || pws == nil || pws == cws || pws.rootID != cws.rootID {
			continue
		}
		emitAddedAndReattachedChildren(out, busName, pws, cws, cws.rootID)
	}
}

func emitAddedAndReattachedChildren(out *[]busSignal, busName string, pws, cws *winSnapshot, nodeID uint64) {
	cNode := cws.nodes[nodeID]
	if cNode == nil {
		return
	}
	pNode := pws.nodes[nodeID]
	if pNode != nil && pNode != cNode && !slices.Equal(pNode.children, cNode.children) {
		reordered := hasReorderedCommonChildren(pNode, cNode, nodeID, cws)
		for i, cid := range cNode.children {
			cChild := cws.nodes[cid]
			if cChild == nil {
				continue
			}
			pChild := pws.nodes[cid]
			if pChild == nil || pChild.parentID != nodeID || reordered[cid] {
				childRef := objectRef{Name: busName, Path: formatNodePath(cws.winEpoch, cid)}
				*out = append(*out, makeObjectEvent(formatNodePath(cws.winEpoch, nodeID), "ChildrenChanged", "add", int32(i), 0, dbus.MakeVariant(childRef)))
			}
		}
	} else if pNode == nil {
		for i, cid := range cNode.children {
			if cws.nodes[cid] != nil && pws.nodes[cid] != nil {
				childRef := objectRef{Name: busName, Path: formatNodePath(cws.winEpoch, cid)}
				*out = append(*out, makeObjectEvent(formatNodePath(cws.winEpoch, nodeID), "ChildrenChanged", "add", int32(i), 0, dbus.MakeVariant(childRef)))
			}
		}
	}
	for _, cid := range cNode.children {
		emitAddedAndReattachedChildren(out, busName, pws, cws, cid)
	}
}

func emitPropertyAndStateChanges(out *[]busSignal, busName string, pairs []nodeDiffPair, added []newNodeEntry) {
	for _, p := range pairs {
		path := formatNodePath(p.ws.winEpoch, p.cur.id)
		if p.prev.parentID != p.cur.parentID {
			parentRef := objectRef{Name: busName, Path: appRootPath}
			if p.cur.parentID != 0 {
				parentRef.Path = formatNodePath(p.ws.winEpoch, p.cur.parentID)
			}
			*out = append(*out, makeObjectEvent(path, "PropertyChange", "accessible-parent", 0, 0, dbus.MakeVariant(parentRef)))
		}
		if p.prev.role != p.cur.role {
			*out = append(*out, makeObjectEvent(path, "PropertyChange", "accessible-role", 0, 0, dbus.MakeVariant(uint32(p.cur.role))))
		}
		if p.prev.name != p.cur.name {
			*out = append(*out, makeObjectEvent(path, "PropertyChange", "accessible-name", 0, 0, dbus.MakeVariant(p.cur.name)))
		}
		if p.prev.description != p.cur.description {
			*out = append(*out, makeObjectEvent(path, "PropertyChange", "accessible-description", 0, 0, dbus.MakeVariant(p.cur.description)))
		}
		if p.prev.ifaces.has(ifaceValue) && p.cur.ifaces.has(ifaceValue) && p.prev.value.current != p.cur.value.current {
			*out = append(*out, makeObjectEvent(path, "PropertyChange", "accessible-value", 0, 0, dbus.MakeVariant(p.cur.value.current)))
		}
	}
	// Emit cleared states (including focus loss) before newly set states (including focus gain).
	for _, p := range pairs {
		emitStateMaskDiff(out, formatNodePath(p.ws.winEpoch, p.cur.id), p.prev.states, p.cur.states, false)
	}
	for _, p := range pairs {
		emitStateMaskDiff(out, formatNodePath(p.ws.winEpoch, p.cur.id), p.prev.states, p.cur.states, true)
	}
	for _, entry := range added {
		if nodeHasState(entry.node.states, StateFocused) {
			path := formatNodePath(entry.ws.winEpoch, entry.node.id)
			*out = append(*out, makeObjectEvent(path, "StateChanged", stateWireNames[StateFocused], 1, 0, zeroEventVar))
		}
	}
}

func emitStateMaskDiff(out *[]busSignal, path dbus.ObjectPath, prev, cur [2]uint32, wantSet bool) {
	if prev == cur {
		return
	}
	for word := range 2 {
		diff := prev[word] ^ cur[word]
		if diff == 0 {
			continue
		}
		for bit := range 32 {
			mask := uint32(1) << uint32(bit)
			if diff&mask == 0 {
				continue
			}
			isSet := (cur[word] & mask) != 0
			if isSet != wantSet {
				continue
			}
			stateIdx := State(word*32 + bit)
			if stateIdx == 0 || stateIdx >= StateLastDefined {
				continue
			}
			name := stateWireNames[stateIdx]
			if name == "" {
				continue
			}
			val := int32(0)
			if isSet {
				val = 1
			}
			*out = append(*out, makeObjectEvent(path, "StateChanged", name, val, 0, zeroEventVar))
		}
	}
}

func emitActiveDescendantAndSelectionChanges(out *[]busSignal, busName string, pairs []nodeDiffPair, added []newNodeEntry) {
	for _, p := range pairs {
		path := formatNodePath(p.ws.winEpoch, p.cur.id)
		if p.prev.activeDescendantID != p.cur.activeDescendantID {
			ref := nullRef
			if p.cur.activeDescendantID != 0 && p.ws.nodes[p.cur.activeDescendantID] != nil {
				ref = objectRef{Name: busName, Path: formatNodePath(p.ws.winEpoch, p.cur.activeDescendantID)}
			}
			*out = append(*out, makeObjectEvent(path, "ActiveDescendantChanged", "", 0, 0, dbus.MakeVariant(ref)))
		}
		if selectionChanged(p.prev, p.cur) {
			*out = append(*out, makeObjectEvent(path, "SelectionChanged", "", 0, 0, zeroEventVar))
		}
	}
	for _, entry := range added {
		if entry.node.activeDescendantID != 0 && entry.ws.nodes[entry.node.activeDescendantID] != nil {
			path := formatNodePath(entry.ws.winEpoch, entry.node.id)
			ref := objectRef{Name: busName, Path: formatNodePath(entry.ws.winEpoch, entry.node.activeDescendantID)}
			*out = append(*out, makeObjectEvent(path, "ActiveDescendantChanged", "", 0, 0, dbus.MakeVariant(ref)))
		}
	}
}

func selectionChanged(prev, cur *pubNode) bool {
	if directSelectionChanged(prev, cur) {
		return true
	}
	return tableSelectionChanged(prev.table, cur.table)
}

func directSelectionChanged(prev, cur *pubNode) bool {
	if prev.selection == cur.selection {
		if prev.selection == nil || slices.Equal(prev.children, cur.children) {
			return false
		}
	}
	var pSel, cSel []int32
	if prev.selection != nil {
		pSel = prev.selection.selectedChildIndices
	}
	if cur.selection != nil {
		cSel = cur.selection.selectedChildIndices
	}
	if len(pSel) != len(cSel) {
		return true
	}
	for i := range pSel {
		pi, ci := pSel[i], cSel[i]
		if pi != ci {
			return true
		}
		var pid, cid uint64
		if pi >= 0 && int(pi) < len(prev.children) {
			pid = prev.children[pi]
		}
		if ci >= 0 && int(ci) < len(cur.children) {
			cid = cur.children[ci]
		}
		if pid != cid {
			return true
		}
	}
	return false
}

func tableSelectionChanged(pt, ct *pubTable) bool {
	if pt == ct {
		return false
	}
	var pRows, cRows []int32
	if pt != nil {
		pRows = pt.selectedRows
	}
	if ct != nil {
		cRows = ct.selectedRows
	}
	if len(pRows) != len(cRows) {
		return true
	}
	for i := range pRows {
		if pRows[i] != cRows[i] {
			return true
		}
		var pID, cID uint64
		if pt != nil {
			pID = pt.rowsByIdx[pRows[i]].nodeID
		}
		if ct != nil {
			cID = ct.rowsByIdx[cRows[i]].nodeID
		}
		if pID != cID {
			return true
		}
	}
	return false
}

func passwordTextChanged(oldT, newT *pubText) bool {
	if oldT.runeCount == 0 && newT.runeCount == 0 {
		return false
	}
	if oldT.secure != newT.secure {
		return true
	}
	if oldT.runeCount != newT.runeCount {
		return true
	}
	if oldT.hasDocHash && newT.hasDocHash && oldT.docHash != newT.docHash {
		return true
	}
	return false
}

func textContentDiffers(oldT, newT *pubText) bool {
	if oldT == newT || (oldT == nil && newT == nil) {
		return false
	}
	if oldT == nil {
		oldT = &pubText{}
	}
	if newT == nil {
		newT = &pubText{}
	}
	if oldT.secure || newT.secure {
		return passwordTextChanged(oldT, newT)
	}
	return oldT.text != newT.text
}

func windowHasTextChange(prevWS, curWS *winSnapshot) bool {
	if prevWS == nil || curWS == nil || prevWS == curWS || prevWS.rootID == 0 || curWS.rootID == 0 || prevWS.rootID != curWS.rootID {
		return false
	}
	for _, id := range curWS.sortedIDs {
		cNode := curWS.nodes[id]
		if cNode == nil {
			continue
		}
		pNode := prevWS.nodes[id]
		if pNode == nil || pNode == cNode {
			continue
		}
		if !pNode.ifaces.has(ifaceText) && !cNode.ifaces.has(ifaceText) {
			continue
		}
		if textContentDiffers(pNode.text, cNode.text) {
			return true
		}
	}
	return false
}

func clampRuneOffset(off, limit int) int32 {
	if off < 0 {
		return 0
	}
	if off > limit {
		return int32(limit)
	}
	return int32(off)
}

func passwordEditOffset(oldT, newT *pubText, kind string) int32 {
	if kind == "delete" {
		if newT.hasSelection {
			return clampRuneOffset(min(newT.anchorRune, newT.caretRune), newT.runeCount)
		}
		if oldT.hasSelection {
			return clampRuneOffset(min(oldT.anchorRune, oldT.caretRune), newT.runeCount)
		}
		return int32(newT.runeCount)
	}
	limit := oldT.runeCount
	if kind == "replace" && oldT.runeCount > 0 {
		limit = oldT.runeCount - 1
	}
	if oldT.hasSelection {
		return clampRuneOffset(min(oldT.anchorRune, oldT.caretRune), limit)
	}
	if newT.hasSelection {
		delta := newT.runeCount - oldT.runeCount
		if delta > 0 && newT.caretRune >= delta {
			return clampRuneOffset(newT.caretRune-delta, limit)
		}
		return clampRuneOffset(min(newT.anchorRune, newT.caretRune), limit)
	}
	return int32(limit)
}

func emitTextChanges(out *[]busSignal, pairs []nodeDiffPair) {
	for _, p := range pairs {
		oldT, newT := p.prev.text, p.cur.text
		if oldT == newT || (oldT == nil && newT == nil) {
			continue
		}
		path := formatNodePath(p.ws.winEpoch, p.cur.id)
		emitTextChangedForNode(out, path, oldT, newT)
	}
}

func emitTextChangedForNode(out *[]busSignal, path dbus.ObjectPath, oldT, newT *pubText) {
	if oldT == nil {
		oldT = &pubText{}
	}
	if newT == nil {
		newT = &pubText{}
	}
	// Never disclose plaintext length deltas or characters for password fields:
	// always emit a single bullet payload with detail2=1.
	if oldT.secure || newT.secure {
		if !passwordTextChanged(oldT, newT) {
			return
		}
		if newT.runeCount < oldT.runeCount {
			pos := passwordEditOffset(oldT, newT, "delete")
			*out = append(*out, makeObjectEvent(path, "TextChanged", "delete", pos, 1, bulletEventVar))
			return
		}
		if newT.runeCount > oldT.runeCount {
			pos := passwordEditOffset(oldT, newT, "insert")
			*out = append(*out, makeObjectEvent(path, "TextChanged", "insert", pos, 1, bulletEventVar))
			return
		}
		// Same-length replacement detected via docHash: emit masked delete+insert.
		pos := passwordEditOffset(oldT, newT, "replace")
		*out = append(*out,
			makeObjectEvent(path, "TextChanged", "delete", pos, 1, bulletEventVar),
			makeObjectEvent(path, "TextChanged", "insert", pos, 1, bulletEventVar),
		)
		return
	}
	if oldT.text == newT.text {
		return
	}
	prefixRunes, oldMidRunes, oldMid, newMidRunes, newMid := diffUTF8ByRune(oldT.text, newT.text)
	if oldMidRunes > 0 {
		*out = append(*out, makeObjectEvent(path, "TextChanged", "delete", int32(prefixRunes), int32(oldMidRunes), dbus.MakeVariant(oldMid)))
	}
	if newMidRunes > 0 {
		*out = append(*out, makeObjectEvent(path, "TextChanged", "insert", int32(prefixRunes), int32(newMidRunes), dbus.MakeVariant(newMid)))
	}
}

func diffUTF8ByRune(oldS, newS string) (prefixRunes, oldMidRunes int, oldMid string, newMidRunes int, newMid string) {
	prefixBytes := 0
	for prefixBytes < len(oldS) && prefixBytes < len(newS) {
		r1, sz1 := utf8.DecodeRuneInString(oldS[prefixBytes:])
		r2, sz2 := utf8.DecodeRuneInString(newS[prefixBytes:])
		if r1 != r2 || sz1 != sz2 {
			break
		}
		prefixBytes += sz1
		prefixRunes++
	}
	oldEnd := len(oldS)
	newEnd := len(newS)
	for oldEnd > prefixBytes && newEnd > prefixBytes {
		r1, sz1 := utf8.DecodeLastRuneInString(oldS[prefixBytes:oldEnd])
		r2, sz2 := utf8.DecodeLastRuneInString(newS[prefixBytes:newEnd])
		if r1 != r2 || sz1 != sz2 {
			break
		}
		oldEnd -= sz1
		newEnd -= sz2
	}
	oldMid = oldS[prefixBytes:oldEnd]
	newMid = newS[prefixBytes:newEnd]
	return prefixRunes, utf8.RuneCountInString(oldMid), oldMid, utf8.RuneCountInString(newMid), newMid
}

func textCaretIfActive(t *pubText) (int32, bool) {
	if t == nil || !t.hasSelection {
		return -1, false
	}
	return int32(t.caretRune), true
}

func emitTextCaretChanges(out *[]busSignal, pairs []nodeDiffPair, added []newNodeEntry) {
	for _, p := range pairs {
		if p.prev.text == p.cur.text {
			continue
		}
		oldCaret, oldOK := textCaretIfActive(p.prev.text)
		newCaret, newOK := textCaretIfActive(p.cur.text)
		if !newOK || (oldOK && oldCaret == newCaret) {
			continue
		}
		*out = append(*out, makeObjectEvent(formatNodePath(p.ws.winEpoch, p.cur.id), "TextCaretMoved", "", newCaret, 0, zeroEventVar))
	}
	for _, entry := range added {
		if caret, ok := textCaretIfActive(entry.node.text); ok {
			*out = append(*out, makeObjectEvent(formatNodePath(entry.ws.winEpoch, entry.node.id), "TextCaretMoved", "", caret, 0, zeroEventVar))
		}
	}
}

func nonEmptySelectionSpan(t *pubText) (start, end int, active bool) {
	if t == nil || !t.hasSelection || t.anchorRune == t.caretRune {
		return 0, 0, false
	}
	return min(t.anchorRune, t.caretRune), max(t.anchorRune, t.caretRune), true
}

func emitTextSelectionChanges(out *[]busSignal, pairs []nodeDiffPair, added []newNodeEntry) {
	for _, p := range pairs {
		if p.prev.text == p.cur.text {
			continue
		}
		ps, pe, pok := nonEmptySelectionSpan(p.prev.text)
		cs, ce, cok := nonEmptySelectionSpan(p.cur.text)
		if pok == cok && ps == cs && pe == ce {
			continue
		}
		*out = append(*out, makeObjectEvent(formatNodePath(p.ws.winEpoch, p.cur.id), "TextSelectionChanged", "", 0, 0, zeroEventVar))
	}
	for _, entry := range added {
		if _, _, ok := nonEmptySelectionSpan(entry.node.text); ok {
			*out = append(*out, makeObjectEvent(formatNodePath(entry.ws.winEpoch, entry.node.id), "TextSelectionChanged", "", 0, 0, zeroEventVar))
		}
	}
}
