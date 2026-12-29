//go:build darwin && !ios && arm64

package darwin

import (
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	nsAccessibilityPriorityMedium int64 = 50
	nsAccessibilityPriorityHigh   int64 = 90
)

var _ platform.Announcer = (*window)(nil)

// Announce implements platform.Announcer using AppKit's announcement
// notification gated by the cached NSWorkspace.isVoiceOverEnabled state.
func (w *window) Announce(message string, assertive bool) platform.AnnounceResult {
	assertMain("Announce")
	if message == "" || w.app == nil || !w.live() || w.hidden {
		return platform.AnnounceNoListener
	}
	if w.ax.disabled {
		return platform.AnnounceUnsupported
	}
	if !w.app.voiceOverEnabled {
		return platform.AnnounceNoListener
	}
	if w.app.nsApp == 0 || nsAccessibilityPostNotificationWithUserInfo == nil ||
		nsAccessibilityAnnouncementRequestedNotification == 0 ||
		nsAccessibilityAnnouncementKey == 0 || nsAccessibilityPriorityKey == 0 {
		return platform.AnnounceUnsupported
	}
	priority := nsAccessibilityPriorityMedium
	if assertive {
		priority = nsAccessibilityPriorityHigh
	}
	withPool(func() {
		userInfo := send(class("NSMutableDictionary"), "dictionaryWithCapacity:", uint64(2))
		send(userInfo, "setObject:forKey:", nsString(message), nsAccessibilityAnnouncementKey)
		send(userInfo, "setObject:forKey:", send(class("NSNumber"), "numberWithInteger:", priority), nsAccessibilityPriorityKey)
		nsAccessibilityPostNotificationWithUserInfo(
			w.app.nsApp,
			nsAccessibilityAnnouncementRequestedNotification,
			userInfo,
		)
	})
	return platform.AnnounceDelivered
}
