//go:build darwin && !ios && arm64

package darwin

import (
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

var _ platform.ScrollbarPreferences = (*app)(nil)

func scrollerStylePreference(style int64) platform.ScrollbarPreference {
	const overlayStyle = 1 // NSScrollerStyleOverlay
	if style == overlayStyle {
		return platform.ScrollbarAutoHide
	}
	return platform.ScrollbarAlways
}

// ScrollbarPreference follows the effective AppKit style, which also
// accounts for the pointing devices when the user's setting is Automatic.
func (a *app) ScrollbarPreference() platform.ScrollbarPreference {
	assertMain("ScrollbarPreference")
	return scrollerStylePreference(int64(send(class("NSScroller"), "preferredScrollerStyle")))
}

// WatchScrollbarPreference observes the AppKit notification until the
// caller clears the callback or the event loop stops.
func (a *app) WatchScrollbarPreference(changed func()) {
	assertMain("WatchScrollbarPreference")
	wasWatching := a.scrollbarPreferenceChanged != nil
	a.scrollbarPreferenceChanged = changed
	if wasWatching == (changed != nil) {
		return
	}
	withPool(func() {
		center := send(class("NSNotificationCenter"), "defaultCenter")
		if changed == nil {
			send(center, "removeObserver:name:object:", a.delegate, nsPreferredScrollerStyleDidChange, objc.ID(0))
		} else {
			send(center, "addObserver:selector:name:object:", a.delegate, sel("preferredScrollerStyleDidChange:"),
				nsPreferredScrollerStyleDidChange, objc.ID(0))
		}
	})
}

func (a *app) reportScrollbarPreferenceChange() {
	if notify := a.scrollbarPreferenceChanged; notify != nil {
		notify()
	}
}
