//go:build darwin && !ios && arm64

package darwin

import (
	"log"
	"os"
	"slices"
	"sync"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/accesskit"
)

// accessKitWindow carries state only for windows using the trial. The root
// staged by SetAccessibility is private until the frame has returned.
type accessKitWindow struct {
	adapter *accesskit.Adapter

	root         *platform.AXNode
	rootChanged  bool
	hostsChanged bool
	focusChanged bool
	updateNeeded bool
	posted       bool
}

var (
	clsAccessKitView      objc.Class
	accessKitViewOnce     sync.Once
	accessKitViewError    error
	accessKitFallbackOnce sync.Once
)

// Opt out before library discovery for bundles without AccessKit.
func accessKitOmittedFromBundle() bool {
	bundle := send(class("NSBundle"), "mainBundle")
	value := send(bundle, "objectForInfoDictionaryKey:", nsString("AmbiAccessKitDisabled"))
	return sendBool(value, "boolValue")
}

func loadWindowAccessKit() *accesskit.Library {
	if os.Getenv("AMBI_ACCESSKIT") != "1" || accesskit.DisabledByBundle() || accessKitOmittedFromBundle() {
		return nil
	}
	lib, err := accesskit.Load()
	if err == nil {
		// The adapter receives our NSView and leaves its class alone. Add
		// the protocol overrides only to views created for this backend.
		accessKitViewOnce.Do(func() {
			clsAccessKitView, accessKitViewError = registerClassGuarded(
				"AmbiPlatformAccessKitView", clsView, nil, []objc.MethodDef{
					{Cmd: sel("accessibilityChildren"), Fn: accessKitChildren},
					{Cmd: sel("accessibilityFocusedUIElement"), Fn: accessKitFocused},
					{Cmd: sel("accessibilityHitTest:"), Fn: accessKitHitTest},
					{Cmd: sel("becomeFirstResponder"), Fn: accessKitResponder},
					{Cmd: sel("resignFirstResponder"), Fn: accessKitResponder},
				})
		})
		err = accessKitViewError
	}
	if err != nil {
		// Controlled degradation boundary: when libaccesskit.dylib is absent or
		// fails to load, return nil so the window falls back to built-in
		// NSAccessibility without crashing.
		accessKitFallbackOnce.Do(func() {
			log.Printf("darwin: AccessKit unavailable, using NSAccessibility: %v", err)
		})
		return nil
	}
	return lib
}

func (w *window) scheduleAccessKitUpdate() {
	kit := w.accessKit
	kit.updateNeeded = true
	if kit.posted || w.inFrame || !w.live() {
		return
	}
	kit.posted = true
	w.app.Post(w.flushAccessKit)
}

func (w *window) syncAccessKitState() {
	kit := w.accessKit
	kit.updateNeeded = false
	if kit.rootChanged {
		kit.adapter.SetRoot(kit.root)
		kit.root, kit.rootChanged = nil, false
	}
	kit.adapter.SetScale(w.scale)
	// The C adapter tracks one focus bit. It represents keyboard focus
	// on the content view, so key-window and first-responder changes
	// both feed it. Read them here, after AppKit has installed them.
	if kit.focusChanged {
		kit.focusChanged = false
		kit.adapter.SetFocused(w.focusReported && w.viewFocused())
	}
}

func (w *window) activateAccessKit() {
	if !w.live() || w.accessKit == nil {
		return
	}
	if notifier, ok := w.h.(interface{ AccessibilityPublicationChanged() }); ok {
		notifier.AccessibilityPublicationChanged()
		if w.live() && !w.inFrame && w.app.pasteboardReads == 0 && isMainThread() &&
			w.frameRequested && !(w.panel != nil && w.hidden) {
			w.deliverFrame(platform.FrameInfo{})
			if !w.closed && !w.frameRequested {
				w.pauseFrames()
				w.cancelFrameTimer()
			}
		}
	}
	if !w.live() || w.accessKit == nil {
		return
	}
	w.accessKit.focusChanged = true
	w.syncAccessKitState()
}

func (w *window) rescheduleAccessKitIfPending() {
	kit := w.accessKit
	if kit != nil && w.live() && (kit.rootChanged || kit.focusChanged || kit.adapter.Pending()) {
		w.scheduleAccessKitUpdate()
	}
}

func (w *window) flushAccessKit() {
	kit := w.accessKit
	if kit == nil {
		return
	}
	kit.posted = false
	// AppKit can start an inner event loop during a handler. The frame's
	// completion schedules another flush in that case.
	if w.inFrame || !w.live() {
		return
	}
	w.syncAccessKitState()
	hostsChanged := kit.hostsChanged
	kit.hostsChanged = false
	kit.adapter.Update()
	if hostsChanged && w.live() {
		nsAccessibilityPostNotification(w.view, nsString("AXLayoutChanged"))
	}
	w.rescheduleAccessKitIfPending()
}

func accessKitResponder(self objc.ID, cmd objc.SEL) bool {
	if a := viewApp(self); a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	} else if a := mainApp(); a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	ok := msgSuperBool(&objcSuper{receiver: self, class: clsAccessKitView}, cmd)
	if w := viewWindow(self); ok && w != nil && w.accessKit != nil {
		w.accessKit.focusChanged = true
		w.scheduleAccessKitUpdate()
	}
	return ok
}

func (h *webHost) webAXVisible() bool {
	return h.view != 0 && webAXVisible(&h.spec)
}

func webAXVisible(spec *platform.HostSpec) bool {
	return webInteractive(spec) && !spec.Clip.Empty()
}

func webHostContainsWindowPoint(h *webHost, point nsPoint) bool {
	p := msgConvPoint(h.container, sel("convertPoint:fromView:"), point, 0)
	b := msgRect(h.container, sel("bounds"))
	return p.X >= b.Origin.X && p.X < b.Origin.X+b.Size.W &&
		p.Y >= b.Origin.Y && p.Y < b.Origin.Y+b.Size.H
}

func (w *window) webAXHitTest(cmd objc.SEL, screen nsPoint) objc.ID {
	if len(w.webOrder) == 0 {
		return 0
	}
	point := msgPointToPt(w.nsWindow, sel("convertPointFromScreen:"), screen)
	// The backmost host was appended first. Hit the topmost native
	// view that contains the point, restricted to its visible clip.
	for _, h := range slices.Backward(w.webOrder) {
		if !h.webAXVisible() {
			continue
		}
		if webHostContainsWindowPoint(h, point) {
			if el := h.view.Send(cmd, screen); el != 0 {
				return el
			}
			return h.view
		}
	}
	return 0
}

func liveAccessKitWindow(self objc.ID) *window {
	w := viewWindow(self)
	if w == nil || !w.live() || w.accessKit == nil {
		return nil
	}
	return w
}

func accessKitChildren(self objc.ID, _ objc.SEL) objc.ID {
	w := liveAccessKitWindow(self)
	if w == nil {
		return 0
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if a := w.app; a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	children := objc.ID(w.accessKit.adapter.Children())
	if !w.live() || w.accessKit == nil {
		return 0
	}
	w.rescheduleAccessKitIfPending()
	var withHosts objc.ID
	for _, h := range w.webOrder {
		if h.webAXVisible() {
			if withHosts == 0 {
				withHosts = send(class("NSMutableArray"), "arrayWithArray:", children)
			}
			send(withHosts, "addObject:", h.view)
		}
	}
	if withHosts != 0 {
		return withHosts
	}
	return children
}

func accessKitFocused(self objc.ID, _ objc.SEL) objc.ID {
	w := liveAccessKitWindow(self)
	if w == nil {
		return 0
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if a := w.app; a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	if !w.focusReported {
		return 0
	}
	if len(w.webHosts) != 0 {
		if host := w.webResponder(); host != nil && host.webAXVisible() {
			return host.view
		}
	}
	if !w.viewFocused() {
		return 0
	}
	focused := objc.ID(w.accessKit.adapter.Focus())
	w.rescheduleAccessKitIfPending()
	return focused
}

func accessKitHitTest(self objc.ID, cmd objc.SEL, screen nsPoint) objc.ID {
	w := liveAccessKitWindow(self)
	if w == nil {
		return 0
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if a := w.app; a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	if hit := w.webAXHitTest(cmd, screen); hit != 0 {
		return hit
	}
	// AccessKit's method takes the original AppKit screen point and
	// handles the window/view conversion and backing scale itself.
	hit := objc.ID(w.accessKit.adapter.HitTest(screen.X, screen.Y))
	w.rescheduleAccessKitIfPending()
	return hit
}
