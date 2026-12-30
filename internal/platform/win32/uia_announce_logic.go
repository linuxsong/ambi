package win32

const (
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

type uiaFallbackStep uint8

const (
	uiaFallbackNone uiaFallbackStep = iota
	uiaFallbackAttach
	uiaFallbackClearName
	uiaFallbackClearLive
	uiaFallbackEmitName
	uiaFallbackEmitLive
	uiaFallbackEmitRegion
)

// uiaAnnounceState is the single converged state field on uiaBridge for
// outbound announcements (Win10 1709+ NotificationEvent queue and the lazy
// Win10 1703 trailing live-region fallback slot).
type uiaAnnounceState struct {
	queue             []uiaAnnouncement
	liveFallbackSlot  *uiaNodeRecord
	lastFallbackMsg   string
	pendingRemovedRID int32
	clearGen          uint32
	forceFallback     bool
}

func (s *uiaAnnounceState) enqueue(message string, assertive bool) {
	if message == "" {
		return
	}
	s.queue = append(s.queue, uiaAnnouncement{message: message, assertive: assertive})
}

func (s *uiaAnnounceState) pushFront(item uiaAnnouncement) {
	if item.message == "" {
		return
	}
	s.queue = append(s.queue, uiaAnnouncement{})
	copy(s.queue[1:], s.queue)
	s.queue[0] = item
}

func (s *uiaAnnounceState) canUsePrimary(hasNative bool) bool {
	return !s.forceFallback && hasNative
}

func (s *uiaAnnounceState) handlePrimaryNotImpl(step uiaAnnouncement, gen uint32) {
	s.forceFallback = true
	if s.clearGen == gen {
		s.pushFront(step)
	}
}

func (s *uiaAnnounceState) clearQueue() {
	// Always bump clearGen even when the queue is already empty so an in-flight
	// primary raiseRootNotification never resurrects a popped item on E_NOTIMPL.
	s.clearGen++
	if len(s.queue) == 0 {
		return
	}
	clear(s.queue)
	s.queue = nil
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

func (s *uiaAnnounceState) hasPending() bool {
	return len(s.queue) > 0 || s.pendingRemovedRID != 0
}

func (s *uiaAnnounceState) fallbackSlotActive() bool {
	return s.liveFallbackSlot != nil && !s.liveFallbackSlot.retired
}

// planFallbackStep derives the single next outbound UIA call solely from
// liveFallbackSlot props, lastFallbackMsg, and queue[0], enabling safe-point
// re-checks after every single outbound step.
func (s *uiaAnnounceState) planFallbackStep() uiaFallbackStep {
	if len(s.queue) == 0 {
		return uiaFallbackNone
	}
	slot := s.liveFallbackSlot
	if slot == nil || slot.retired {
		return uiaFallbackAttach
	}
	cur := s.queue[0]
	if s.lastFallbackMsg == cur.message {
		if slot.props.name != "" {
			return uiaFallbackClearName
		}
		if slot.props.liveSetting != uiaLiveSettingOff {
			return uiaFallbackClearLive
		}
	}
	targetLive := uiaLiveSettingForAssertive(cur.assertive)
	if slot.props.name != cur.message {
		return uiaFallbackEmitName
	}
	if slot.props.liveSetting != targetLive {
		return uiaFallbackEmitLive
	}
	return uiaFallbackEmitRegion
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

// uiaLiveFallbackProps configures the lazy Win10 1703 status live-region slot.
// Both isControl and isContent must be true: Win11 UIAutomationCore retargets
// LiveRegionChanged from IsControlElement=false nodes up to the window root on
// default TreeScope_Subtree subscriptions (dropping Name and LiveSetting), and
// Chromium, Gecko, AccessKit Windows, and uia_tree.go all mark status controls
// as control+content elements.
func uiaLiveFallbackProps(message string, liveSetting int32) uiaNodeProps {
	return uiaNodeProps{
		role:           "status",
		controlType:    uiaControlTypeGroup,
		name:           message,
		ariaRole:       "status",
		isControl:      true,
		isContent:      true,
		isEnabled:      true,
		isDataValid:    true,
		offscreen:      true,
		hasLiveSetting: true,
		liveSetting:    liveSetting,
	}
}

// uiaNavigateWithTrailingSlot symmetrically appends slot as the final child of
// tree.root without mutating tree.root.children or uia_tree.go.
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
