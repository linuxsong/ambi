//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"slices"
)

// fallbackSlotBase reserves a disjoint high-bit node ID namespace (>= 1<<62)
// for legacy hidden Status announcement slots so they can never collide with
// regular semantic node IDs.
const fallbackSlotBase uint64 = 1 << 62

type announceItem struct {
	message   string
	assertive bool
}

type fallbackAnnounceState struct {
	slotID       uint64
	attached     bool
	publishedMsg string
	liveMode     string
}

func (s *fallbackAnnounceState) reset() {
	*s = fallbackAnnounceState{}
}

func buildFallbackStatusNode(slotID, rootID uint64, indexInParent int32, message, liveMode string) *pubNode {
	if liveMode == "" {
		liveMode = "off"
	}
	return &pubNode{
		id:            slotID,
		parentID:      rootID,
		indexInParent: indexInParent,
		ifaces:        ifaceAccessible | ifaceComponent,
		role:          RoleStatusBar,
		rawRole:       "status",
		name:          message,
		states:        StateBitmask(StateVisible, StateShowing, StateEnabled, StateSensitive),
		attrs: []attrKV{
			{key: "xml-roles", value: "status"},
			{key: "live", value: liveMode},
			{key: "container-live", value: liveMode},
		},
		layer: LayerWidget,
		alpha: 1.0,
	}
}

func (a *WindowAdapter) resetAnnouncements() {
	a.announceQueue = nil
	a.fallbackAnnounce.reset()
	if a.mgr != nil {
		a.mgr.cancelWindowAnnouncements(a.winID)
	}
}

func (a *WindowAdapter) enqueueAnnounceItem(item announceItem) {
	limit := defaultOrderedEventCap
	if a.mgr != nil && a.mgr.orderedCap > 0 {
		limit = a.mgr.orderedCap
	}
	if len(a.announceQueue) >= limit {
		copy(a.announceQueue, a.announceQueue[1:])
		a.announceQueue[len(a.announceQueue)-1] = item
		return
	}
	a.announceQueue = append(a.announceQueue, item)
}

// Announce enqueues a live announcement. When Registry reports an
// object:announcement listener, it emits Event.Object.Announcement directly;
// otherwise it falls back to a high-bit hidden Status slot with two-frame
// clear-then-announce semantics for identical consecutive messages.
func (a *WindowAdapter) Announce(message string, assertive bool) {
	if a == nil || a.closed || !a.active || a.root == nil || message == "" {
		return
	}
	clean := sanitizeText(message)
	if clean == "" {
		return
	}
	a.enqueueAnnounceItem(announceItem{message: clean, assertive: assertive})
	if a.dirty {
		return
	}
	if a.mgr.hasAnnounceListener.Load() {
		if a.fallbackAnnounce.attached {
			a.publishCurrentTree()
			return
		}
		a.flushDirectAnnouncements()
		return
	}
	a.publishCurrentTree()
}

// ClearAnnouncements empties the pending announcement queue, cancels unsent
// direct Announcement signals, and detaches any mounted legacy fallback slot.
func (a *WindowAdapter) ClearAnnouncements() {
	if a == nil || a.closed {
		return
	}
	wasDirty := a.dirty
	hadSlot := a.fallbackAnnounce.attached
	a.resetAnnouncements()
	if !hadSlot {
		return
	}
	a.dirty = true
	if !wasDirty && a.active && a.root != nil {
		a.publishCurrentTree()
	}
}

func (a *WindowAdapter) flushDirectAnnouncements() {
	if len(a.announceQueue) == 0 || !a.mgr.hasAnnounceListener.Load() {
		return
	}
	items := a.announceQueue
	a.announceQueue = nil
	for _, item := range items {
		a.mgr.enqueueAnnouncement(a.winID, a.policyGen, a.winEpoch, item.message, item.assertive)
	}
}

// applyFallbackAnnouncementForBuild prepares the next single-frame fallback
// Status node step for ws (if !hasAnnounceListener) and returns the updated
// fallback state plus whether another step remains queued.
func (a *WindowAdapter) applyFallbackAnnouncementForBuild(ws *winSnapshot) (fallbackAnnounceState, int, bool) {
	next := a.fallbackAnnounce
	if ws == nil || ws.rootID == 0 || a.mgr.hasAnnounceListener.Load() {
		next.reset()
		return next, 0, false
	}
	consumed := 0
	if len(a.announceQueue) > 0 {
		head := a.announceQueue[0]
		if next.attached && next.publishedMsg == head.message {
			next.publishedMsg = ""
			next.liveMode = "off"
		} else {
			if next.slotID == 0 {
				next.slotID = a.mgr.allocFallbackID()
			}
			next.attached = true
			next.publishedMsg = head.message
			if head.assertive {
				next.liveMode = "assertive"
			} else {
				next.liveMode = "polite"
			}
			consumed = 1
		}
	}
	if next.attached {
		attachFallbackNode(ws, next.slotID, next.publishedMsg, next.liveMode)
	}
	morePending := len(a.announceQueue) > consumed
	return next, consumed, morePending
}

func attachFallbackNode(ws *winSnapshot, slotID uint64, message, liveMode string) {
	root := ws.nodes[ws.rootID]
	if root == nil || slotID == 0 {
		return
	}
	slotNode := buildFallbackStatusNode(slotID, ws.rootID, int32(len(root.children)), message, liveMode)
	ws.nodes[slotID] = slotNode
	root.children = append(root.children, slotID)
	if len(ws.sortedIDs) == 0 || slotID > ws.sortedIDs[len(ws.sortedIDs)-1] {
		ws.sortedIDs = append(ws.sortedIDs, slotID)
		return
	}
	ws.sortedIDs = append(ws.sortedIDs, slotID)
	slices.Sort(ws.sortedIDs)
}

func (a *WindowAdapter) detachFallbackIfListenerOnline() bool {
	if !a.fallbackAnnounce.attached || !a.mgr.hasAnnounceListener.Load() || a.root == nil {
		return false
	}
	a.dirty = true
	return true
}
