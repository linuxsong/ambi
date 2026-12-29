package win32

const (
	uiaEventIDLiveRegionChanged int32 = 20024

	uiaNotificationKindActionCompleted int32 = 2

	uiaNotificationProcessingImportantMostRecent   int32 = 1
	uiaNotificationProcessingCurrentThenMostRecent int32 = 4

	uiaAnnounceActivityID = "ambi.announce"

	// uiaLiveFallbackParentKey stays disjoint from uiaRootKey (-1) and every
	// semantic node key (id != "" or parentRuntimeID >= 0).
	uiaLiveFallbackParentKey int32 = -2
)

type uiaAnnouncement struct {
	message   string
	assertive bool
}

type uiaFallbackActionKind uint8

const (
	uiaFallbackNone uiaFallbackActionKind = iota
	uiaFallbackAttach
	uiaFallbackClear
	uiaFallbackEmit
)

// uiaAnnounceState is the single converged state field on uiaBridge for
// outbound announcements (Win10 1709+ NotificationEvent queue and the lazy
// Win10 1703 RawView trailing live-region fallback slot).
type uiaAnnounceState struct {
	queue             []uiaAnnouncement
	liveFallbackSlot  *uiaNodeRecord
	lastFallbackMsg   string
	retireSlotPending bool
}

func (s *uiaAnnounceState) enqueue(message string, assertive bool) {
	if message == "" {
		return
	}
	s.queue = append(s.queue, uiaAnnouncement{message: message, assertive: assertive})
}

func (s *uiaAnnounceState) clearQueue() {
	if len(s.queue) == 0 {
		return
	}
	clear(s.queue)
	s.queue = nil
}

// clear drops queued announcements and flags an active 1703 fallback slot for
// deferred ChildRemoved + retirement at the next UI safe point. It returns true
// only when retireSlotPending transitions from false to true.
func (s *uiaAnnounceState) clear() bool {
	s.clearQueue()
	if s.liveFallbackSlot == nil || s.liveFallbackSlot.retired {
		s.liveFallbackSlot = nil
		s.lastFallbackMsg = ""
		s.retireSlotPending = false
		return false
	}
	if s.retireSlotPending {
		return false
	}
	s.retireSlotPending = true
	return true
}

func (s *uiaAnnounceState) pop() (uiaAnnouncement, bool) {
	if len(s.queue) == 0 {
		return uiaAnnouncement{}, false
	}
	item := s.queue[0]
	n := len(s.queue)
	if n <= 1 {
		s.queue[0] = uiaAnnouncement{}
		s.queue = nil
		return item, true
	}
	copy(s.queue, s.queue[1:])
	s.queue[n-1] = uiaAnnouncement{}
	s.queue = s.queue[:n-1]
	return item, true
}

func (s *uiaAnnounceState) needsFallbackRetire() bool {
	return s.retireSlotPending && s.liveFallbackSlot != nil && !s.liveFallbackSlot.retired
}

func (s *uiaAnnounceState) hasPending() bool {
	return len(s.queue) > 0 || s.needsFallbackRetire()
}

// fallbackSlotActive reports whether the 1703 fallback slot is currently
// visible in the RawView tail. Pending removals hide it immediately while
// keeping its COM shell alive until ChildRemoved finishes outbound delivery.
func (s *uiaAnnounceState) fallbackSlotActive() bool {
	return s.liveFallbackSlot != nil && !s.liveFallbackSlot.retired && !s.retireSlotPending
}

func (s *uiaAnnounceState) planFallbackStep() uiaFallbackActionKind {
	if len(s.queue) == 0 {
		return uiaFallbackNone
	}
	if s.liveFallbackSlot == nil || s.liveFallbackSlot.retired {
		return uiaFallbackAttach
	}
	if s.lastFallbackMsg == s.queue[0].message {
		return uiaFallbackClear
	}
	return uiaFallbackEmit
}

func uiaNotificationParams(assertive bool) (kind, processing int32, activityID string) {
	processing = uiaNotificationProcessingCurrentThenMostRecent
	if assertive {
		processing = uiaNotificationProcessingImportantMostRecent
	}
	return uiaNotificationKindActionCompleted, processing, uiaAnnounceActivityID
}

func uiaLiveSettingForAssertive(assertive bool) int32 {
	if assertive {
		return uiaLiveSettingAssertive
	}
	return uiaLiveSettingPolite
}

func uiaLiveFallbackProps(message string, liveSetting int32) uiaNodeProps {
	return uiaNodeProps{
		role:           "status",
		controlType:    uiaControlTypeGroup,
		name:           message,
		ariaRole:       "status",
		isControl:      false,
		isContent:      false,
		isEnabled:      true,
		isDataValid:    true,
		offscreen:      true,
		hasLiveSetting: true,
		liveSetting:    liveSetting,
	}
}

// uiaNavigateWithTrailingSlot symmetrically appends slot as the final RawView
// child of tree.root without mutating tree.root.children or uia_tree.go.
func uiaNavigateWithTrailingSlot(tree *uiaTree, slot, rec *uiaNodeRecord, direction int32) *uiaNodeRecord {
	if tree == nil || rec == nil || rec.retired {
		return nil
	}
	if slot == nil || slot.retired || tree.root == nil || tree.root.retired {
		return tree.navigate(rec, direction)
	}
	root := tree.root
	switch direction {
	case uiaNavParent:
		if rec == slot {
			return root
		}
		return tree.navigate(rec, direction)
	case uiaNavFirstChild:
		if rec == slot {
			return nil
		}
		if rec == root && len(root.children) == 0 {
			return slot
		}
		return tree.navigate(rec, direction)
	case uiaNavLastChild:
		if rec == slot {
			return nil
		}
		if rec == root {
			return slot
		}
		return tree.navigate(rec, direction)
	case uiaNavNextSibling:
		if rec == slot {
			return nil
		}
		if rec.parent == root && len(root.children) > 0 && root.children[len(root.children)-1] == rec {
			return slot
		}
		return tree.navigate(rec, direction)
	case uiaNavPreviousSibling:
		if rec == slot {
			if len(root.children) == 0 {
				return nil
			}
			return root.children[len(root.children)-1]
		}
		return tree.navigate(rec, direction)
	default:
		return nil
	}
}
