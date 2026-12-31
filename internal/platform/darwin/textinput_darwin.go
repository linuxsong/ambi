//go:build darwin && !ios && arm64

package darwin

import "github.com/linuxsong/ambi/internal/platform"

// SetTextInput declares the focused self-drawn text field (nil when none).
// The content view edits through its NSTextInputClient input context (ADR-022).
func (w *window) SetTextInput(ti *platform.TextInput) {
	assertMain("Window.SetTextInput")
	if w.closed {
		return
	}
	withPool(func() {
		toggled, applied := w.setDrawn(ti)
		if !applied || w.closed {
			return
		}
		if w.ime.drawn && send(w.nsWindow, "firstResponder") != w.view {
			send(w.nsWindow, "makeFirstResponder:", w.view)
		}
		w.updateSecureInput(w.viewFocused())
		if toggled {
			// AppKit caches the first responder's input context; the
			// content view's appears or goes away with focused text fields.
			send(w.app.nsApp, "updateWindows")
		}
		if kit := w.accessKit; kit != nil && kit.adapter.Invalidate() {
			w.scheduleAccessKitUpdate()
		}
	})
}
