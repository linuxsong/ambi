//go:build darwin && !ios && arm64

package darwin

import (
	"sync"
	"sync/atomic"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// Objective-C classes are registered exactly once per process; each method
// costs one purego callback slot (the process limit is ~2000), so nothing
// here may run per window or per event.
var (
	classesOnce sync.Once
	classesErr  error

	clsView                 objc.Class // AmbiPlatformView : NSView
	clsWindow               objc.Class // AmbiPlatformWindow : NSWindow
	clsUtilityPanel         objc.Class // AmbiPlatformUtilityPanel : NSPanel
	clsWindowDelegate       objc.Class // AmbiPlatformWindowDelegate : NSObject
	clsAppDelegate          objc.Class // AmbiPlatformAppDelegate : NSObject
	clsMenuTarget           objc.Class // AmbiPlatformMenuTarget : NSObject
	clsTrayTarget           objc.Class // AmbiPlatformTrayTarget : NSObject
	clsTrayPanel            objc.Class // AmbiPlatformPanel : NSPanel
	clsAXBase               objc.Class // AmbiPlatformAXBase : NSAccessibilityElement
	clsAXElement            objc.Class // AmbiPlatformAXElement : AmbiPlatformAXBase
	clsAXSlider             objc.Class // AmbiPlatformAXSlider : AmbiPlatformAXElement
	clsAXSliderValue        objc.Class // AmbiPlatformAXSliderValue : AmbiPlatformAXSlider
	clsAXSelectable         objc.Class // AmbiPlatformAXSelectable : AmbiPlatformAXElement
	clsAXExpandable         objc.Class // AmbiPlatformAXExpandable : AmbiPlatformAXElement
	clsAXDisclosable        objc.Class // AmbiPlatformAXDisclosable : AmbiPlatformAXElement
	clsAXSelectableExpand   objc.Class // AmbiPlatformAXSelectableExpandable : AmbiPlatformAXSelectable
	clsAXSelectableDisclose objc.Class // AmbiPlatformAXSelectableDisclosable : AmbiPlatformAXSelectable
	clsAXValue              objc.Class // AmbiPlatformAXValue : AmbiPlatformAXElement
	clsAXExpandableValue    objc.Class // AmbiPlatformAXExpandableValue : AmbiPlatformAXExpandable
	clsAXTextField          objc.Class // AmbiPlatformAXTextField : AmbiPlatformAXElement
	clsAXEditableText       objc.Class // AmbiPlatformAXEditableTextField : AmbiPlatformAXTextField
	clsPasteboardOwner      objc.Class // AmbiPlatformPasteboardOwner : NSObject
	clsSharingDelegate      objc.Class // AmbiPlatformSharingDelegate : NSObject
	clsMetalLayerDelegate   objc.Class // AmbiMetalLayerDelegate : NSObject (thread-safe sublayer delegate)
	metalLayerNSNull        objc.ID    // retained [NSNull null]
	metalLayerOcclusions    sync.Map   // objc.ID -> *atomic.Uint64
)

func registerClasses() error {
	classesOnce.Do(func() { classesErr = doRegisterClasses() })
	return classesErr
}

func doRegisterClasses() error {
	var err error
	reg := func(name, super string, methods []objc.MethodDef) objc.Class {
		if err != nil {
			return 0
		}
		var c objc.Class
		c, err = registerClassGuarded(name, objc.GetClass(super), nil, methods)
		return c
	}
	clsView = reg("AmbiPlatformView", "NSView", viewMethods())
	if err == nil {
		err = addTextInputClient(clsView)
	}
	clsWindow = reg("AmbiPlatformWindow", "NSWindow", windowClassMethods(&clsWindow))
	clsUtilityPanel = reg("AmbiPlatformUtilityPanel", "NSPanel", windowClassMethods(&clsUtilityPanel))
	clsWindowDelegate = reg("AmbiPlatformWindowDelegate", "NSObject", windowDelegateMethods())
	clsAppDelegate = reg("AmbiPlatformAppDelegate", "NSObject", appDelegateMethods())
	clsMenuTarget = reg("AmbiPlatformMenuTarget", "NSObject", menuTargetMethods())
	clsTrayTarget = reg("AmbiPlatformTrayTarget", "NSObject", trayTargetMethods())
	clsTrayPanel = reg("AmbiPlatformPanel", "NSPanel", trayPanelMethods())
	clsPasteboardOwner = reg("AmbiPlatformPasteboardOwner", "NSObject", pasteboardOwnerMethods())
	clsSharingDelegate = reg("AmbiPlatformSharingDelegate", "NSObject", sharingDelegateMethods())
	metalLayerNSNull = send(class("NSNull"), "null")
	if metalLayerNSNull != 0 {
		send(metalLayerNSNull, "retain")
	}
	clsMetalLayerDelegate = reg("AmbiMetalLayerDelegate", "NSObject", []objc.MethodDef{
		{Cmd: sel("window"), Fn: func(self objc.ID, _ objc.SEL) objc.ID {
			return self
		}},
		{Cmd: sel("occlusionState"), Fn: func(self objc.ID, _ objc.SEL) uint64 {
			if v, ok := metalLayerOcclusions.Load(self); ok {
				return v.(*atomic.Uint64).Load()
			}
			return occlusionVisible
		}},
		{Cmd: sel("actionForLayer:forKey:"), Fn: func(_ objc.ID, _ objc.SEL, _, _ objc.ID) objc.ID {
			return metalLayerNSNull
		}},
	})
	registerMetalPresentationClass(reg)
	clsAXBase = reg("AmbiPlatformAXBase", "NSAccessibilityElement", []objc.MethodDef{
		{Cmd: sel("accessibilityAttributeNames"), Fn: axBaseAttributeNames},
		{Cmd: sel("accessibilityAttributeValue:"), Fn: axBaseAttributeValue},
	})
	clsAXElement = reg("AmbiPlatformAXElement", "AmbiPlatformAXBase", []objc.MethodDef{
		{Cmd: sel("accessibilityPerformPress"), Fn: axPerformPress},
		{Cmd: sel("setAccessibilityFocused:"), Fn: axSetFocused},
		{Cmd: sel("isAccessibilityFocused"), Fn: axIsFocused},
	})
	// Range controls (sliders, split dividers): AppKit lists the
	// increment and decrement actions of the classes implementing them.
	clsAXSlider = reg("AmbiPlatformAXSlider", "AmbiPlatformAXElement", []objc.MethodDef{
		{Cmd: sel("accessibilityPerformIncrement"), Fn: axPerformIncrement},
		{Cmd: sel("accessibilityPerformDecrement"), Fn: axPerformDecrement},
	})
	// Non-text writable subclasses expose only the setters supported by each
	// node so AppKit reports attribute settability accurately.
	clsAXSliderValue = reg("AmbiPlatformAXSliderValue", "AmbiPlatformAXSlider", []objc.MethodDef{
		{Cmd: sel("setAccessibilityValue:"), Fn: axSetValue},
	})
	clsAXSelectable = reg("AmbiPlatformAXSelectable", "AmbiPlatformAXElement", []objc.MethodDef{
		{Cmd: sel("setAccessibilitySelected:"), Fn: axSetSelected},
	})
	clsAXExpandable = reg("AmbiPlatformAXExpandable", "AmbiPlatformAXElement", []objc.MethodDef{
		{Cmd: sel("setAccessibilityExpanded:"), Fn: axSetExpanded},
	})
	clsAXDisclosable = reg("AmbiPlatformAXDisclosable", "AmbiPlatformAXElement", []objc.MethodDef{
		{Cmd: sel("setAccessibilityDisclosed:"), Fn: axSetDisclosed},
	})
	clsAXSelectableExpand = reg("AmbiPlatformAXSelectableExpandable", "AmbiPlatformAXSelectable", []objc.MethodDef{
		{Cmd: sel("setAccessibilityExpanded:"), Fn: axSetExpanded},
	})
	clsAXSelectableDisclose = reg("AmbiPlatformAXSelectableDisclosable", "AmbiPlatformAXSelectable", []objc.MethodDef{
		{Cmd: sel("setAccessibilityDisclosed:"), Fn: axSetDisclosed},
	})
	clsAXValue = reg("AmbiPlatformAXValue", "AmbiPlatformAXElement", []objc.MethodDef{
		{Cmd: sel("setAccessibilityValue:"), Fn: axSetValue},
	})
	clsAXExpandableValue = reg("AmbiPlatformAXExpandableValue", "AmbiPlatformAXExpandable", []objc.MethodDef{
		{Cmd: sel("setAccessibilityValue:"), Fn: axSetValue},
	})
	// Text fields: the text attributes (axtext_darwin.go), added with the
	// protocol's encodings like the view's NSTextInputClient methods.
	clsAXTextField = reg("AmbiPlatformAXTextField", "AmbiPlatformAXElement", nil)
	if err == nil {
		err = addAXText(clsAXTextField, axTextMethods)
	}
	// Editable ones add the setters: AppKit tells other processes the
	// attributes whose setters the class implements are settable.
	clsAXEditableText = reg("AmbiPlatformAXEditableTextField", "AmbiPlatformAXTextField", nil)
	if err == nil {
		err = addAXText(clsAXEditableText, axEditableTextMethods)
	}
	return err
}

// viewWindow returns the live window owning a content view (main thread).
func viewWindow(self objc.ID) *window {
	if !isMainThread() {
		return nil
	}
	return viewWindows[self]
}

func delegateWindow(self objc.ID) *window {
	if !isMainThread() {
		return nil
	}
	return delegateWindows[self]
}

func nsWindowLookup(self objc.ID) *window {
	if !isMainThread() {
		return nil
	}
	return nsWindows[self]
}

func windowClassMethods(definingClass *objc.Class) []objc.MethodDef {
	return []objc.MethodDef{
		{Cmd: sel("canBecomeKeyWindow"), Fn: func(self objc.ID, cmd objc.SEL) bool {
			if w := nsWindowLookup(self); w != nil && w.refusesKeyForModal() {
				return false
			}
			return msgSuperBool(&objcSuper{receiver: self, class: *definingClass}, cmd)
		}},
		{Cmd: sel("canBecomeMainWindow"), Fn: func(self objc.ID, cmd objc.SEL) bool {
			if w := nsWindowLookup(self); w != nil && w.refusesKeyForModal() {
				return false
			}
			return msgSuperBool(&objcSuper{receiver: self, class: *definingClass}, cmd)
		}},
	}
}

// targetTray returns the open tray of a tray target (main thread).
func targetTray(self objc.ID) *tray {
	if !isMainThread() {
		return nil
	}
	return trayTargets[self]
}

func viewApp(self objc.ID) *app {
	if w := viewWindow(self); w != nil {
		return w.app
	}
	return nil
}

func mainApp() *app {
	if isMainThread() {
		return theApp
	}
	return nil
}

type eventIMP = func(self objc.ID, _ objc.SEL, event objc.ID)

func pointerIMP(phase platform.PointerPhase, button platform.PointerButton) eventIMP {
	return func(self objc.ID, _ objc.SEL, event objc.ID) {
		if w := viewWindow(self); w != nil {
			if a := w.app; a != nil {
				a.enterCallback()
				defer a.leaveCallback()
			}
			w.pointer(event, phase, button)
		}
	}
}

func otherPointerIMP(phase platform.PointerPhase) eventIMP {
	return func(self objc.ID, _ objc.SEL, event objc.ID) {
		if w := viewWindow(self); w != nil {
			if a := w.app; a != nil {
				a.enterCallback()
				defer a.leaveCallback()
			}
			if b, ok := w.otherButton(event); ok {
				w.pointer(event, phase, b)
			}
		}
	}
}

func viewMethods() []objc.MethodDef {
	yes := func(objc.ID, objc.SEL) bool { return true }
	methods := []objc.MethodDef{
		{Cmd: sel("isFlipped"), Fn: yes},
		{Cmd: sel("acceptsFirstResponder"), Fn: func(objc.ID, objc.SEL) bool { return true }},
		{Cmd: sel("acceptsFirstMouse:"), Fn: func(objc.ID, objc.SEL, objc.ID) bool { return true }},
		{Cmd: sel("mouseDownCanMoveWindow"), Fn: func(objc.ID, objc.SEL) bool { return false }},
		{Cmd: sel("viewDidChangeEffectiveAppearance"), Fn: func(self objc.ID, cmd objc.SEL) {
			if a := viewApp(self); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
			}
			msgSuperVoid(&objcSuper{receiver: self, class: clsView}, cmd)
			if w := viewWindow(self); w != nil {
				w.scheduleTitleBarUpdate()
			}
		}},
		// The view is an NSTextInputClient for Drawn fields only. Elsewhere
		// it has no input context, so input methods stay out of it exactly
		// as before it adopted the protocol.
		{Cmd: sel("inputContext"), Fn: func(self objc.ID, cmd objc.SEL) objc.ID {
			if w := viewWindow(self); w == nil || !w.ime.drawn {
				return 0
			}
			return msgSuperRetID(&objcSuper{receiver: self, class: clsView}, cmd)
		}},
		{Cmd: sel("becomeFirstResponder"), Fn: func(self objc.ID, cmd objc.SEL) bool {
			if a := viewApp(self); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
			}
			ok := msgSuperBool(&objcSuper{receiver: self, class: clsView}, cmd)
			if w := viewWindow(self); w != nil && ok {
				w.updateSecureInput(true)
			}
			return ok
		}},
		{Cmd: sel("resignFirstResponder"), Fn: func(self objc.ID, cmd objc.SEL) bool {
			if a := viewApp(self); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
			}
			if w := viewWindow(self); w != nil {
				w.endComposition()
				w.updateSecureInput(false)
			}
			return msgSuperBool(&objcSuper{receiver: self, class: clsView}, cmd)
		}},
		// External accessibility queries activate built-in NSAccessibility
		// lazily (AccessKit windows override these three selectors).
		{Cmd: sel("accessibilityChildren"), Fn: axViewChildren},
		{Cmd: sel("accessibilityFocusedUIElement"), Fn: axViewFocused},
		{Cmd: sel("accessibilityHitTest:"), Fn: axViewHitTest},
		// Content comes from the isolated child CAMetalLayer; never let AppKit
		// draw a bitmap into the backing layer or bind the view as CAMetalLayer delegate.
		{Cmd: sel("wantsUpdateLayer"), Fn: func(objc.ID, objc.SEL) bool { return true }},
		{Cmd: sel("updateLayer"), Fn: func(objc.ID, objc.SEL) {}},
		{Cmd: sel("makeBackingLayer"), Fn: func(objc.ID, objc.SEL) objc.ID {
			return send(class("CALayer"), "layer")
		}},
		{Cmd: sel("mouseDown:"), Fn: pointerIMP(platform.PointerDown, platform.PointerButtonPrimary)},
		{Cmd: sel("mouseUp:"), Fn: pointerIMP(platform.PointerUp, platform.PointerButtonPrimary)},
		{Cmd: sel("mouseDragged:"), Fn: pointerIMP(platform.PointerMove, platform.PointerButtonPrimary)},
		{Cmd: sel("mouseMoved:"), Fn: pointerIMP(platform.PointerMove, platform.PointerButtonNone)},
		{Cmd: sel("mouseEntered:"), Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
			if w := viewWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				w.pointerInside = true
			}
		}},
		{Cmd: sel("mouseExited:"), Fn: pointerIMP(platform.PointerLeave, platform.PointerButtonNone)},
		{Cmd: sel("rightMouseDown:"), Fn: pointerIMP(platform.PointerDown, platform.PointerButtonSecondary)},
		{Cmd: sel("rightMouseUp:"), Fn: pointerIMP(platform.PointerUp, platform.PointerButtonSecondary)},
		{Cmd: sel("rightMouseDragged:"), Fn: pointerIMP(platform.PointerMove, platform.PointerButtonSecondary)},
		{Cmd: sel("otherMouseDown:"), Fn: otherPointerIMP(platform.PointerDown)},
		{Cmd: sel("otherMouseUp:"), Fn: otherPointerIMP(platform.PointerUp)},
		{Cmd: sel("otherMouseDragged:"), Fn: otherPointerIMP(platform.PointerMove)},
		{Cmd: sel("scrollWheel:"), Fn: func(self objc.ID, _ objc.SEL, event objc.ID) {
			if w := viewWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				w.scroll(event)
			}
		}},
		{Cmd: sel("magnifyWithEvent:"), Fn: func(self objc.ID, _ objc.SEL, event objc.ID) {
			if w := viewWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				w.magnify(event)
			}
		}},
		{Cmd: sel("keyDown:"), Fn: func(self objc.ID, _ objc.SEL, event objc.ID) {
			if w := viewWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				w.keyDown(event)
			}
		}},
		// While the ui records a shortcut (SetKeyCapture), the content view
		// takes key equivalents as plain key presses. AppKit offers them
		// to the key window's views before the main menu, so menu items
		// (Quit, Close Window, the application's) do not fire.
		{Cmd: sel("performKeyEquivalent:"), Fn: func(self objc.ID, cmd objc.SEL, event objc.ID) bool {
			if a := viewApp(self); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
			}
			if w := viewWindow(self); w != nil && w.keyCapture && contentViewFocused(self) &&
				send(event, "type") == eventTypeKeyDown {
				w.keyDown(event)
				return true
			}
			if w := viewWindow(self); w != nil && w.webKeyEquivalent(event) {
				return true
			}
			return msgSuperIDBool(&objcSuper{receiver: self, class: clsView}, cmd, event)
		}},
		{Cmd: sel("keyUp:"), Fn: func(self objc.ID, _ objc.SEL, event objc.ID) {
			if w := viewWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				w.keyUp(event)
			}
		}},
		{Cmd: sel("flagsChanged:"), Fn: func(self objc.ID, _ objc.SEL, event objc.ID) {
			if w := viewWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				w.flagsChanged(event)
			}
		}},
		{Cmd: sel("resetCursorRects"), Fn: func(self objc.ID, _ objc.SEL) {
			if w := viewWindow(self); w != nil && !w.closed {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				w.resetCursorRects()
			}
		}},
		{Cmd: sel("viewDidChangeBackingProperties"), Fn: func(self objc.ID, _ objc.SEL) {
			if w := viewWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				w.handleResize()
			}
		}},
		{Cmd: sel("validateMenuItem:"), Fn: func(self objc.ID, _ objc.SEL, item objc.ID) bool {
			if contentViewFocused(self) {
				return true
			}
			return validateInChain(send(self, "nextResponder"), item)
		}},
		{Cmd: sel("wantsPeriodicDraggingUpdates"), Fn: func(objc.ID, objc.SEL) bool { return false }},
		{Cmd: sel("draggingEntered:"), Fn: func(self objc.ID, _ objc.SEL, sender objc.ID) uint64 {
			if w := viewWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				return w.draggingMove(sender)
			}
			return nsDragOperationNone
		}},
		{Cmd: sel("draggingUpdated:"), Fn: func(self objc.ID, _ objc.SEL, sender objc.ID) uint64 {
			if w := viewWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				return w.draggingMove(sender)
			}
			return nsDragOperationNone
		}},
		{Cmd: sel("draggingExited:"), Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
			if w := viewWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				w.draggingExited()
			}
		}},
		{Cmd: sel("prepareForDragOperation:"), Fn: func(self objc.ID, _ objc.SEL, sender objc.ID) bool {
			if w := viewWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				return w.prepareForDragOperation(sender)
			}
			return false
		}},
		{Cmd: sel("performDragOperation:"), Fn: func(self objc.ID, _ objc.SEL, sender objc.ID) bool {
			if w := viewWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				return w.performDragOperation(sender)
			}
			return false
		}},
	}
	// The standard Edit menu actions. Without a responder for them, AppKit
	// disables the role items while the content view is first responder,
	// and a disabled item still swallows its key equivalent: Command-C, -A,
	// -Z ... would never reach the ui (selectable-text copy, key bindings).
	// The content view turns them back into the key chord they stand for.
	// NSTextView implements copy: and friends but not undo:/redo: (NSWindow
	// does), so while a text island is focused these forward up the chain.
	for _, a := range editActions {
		ev := platform.KeyEvent{Down: true, Key: a.key, Mods: a.mods}
		methods = append(methods, objc.MethodDef{Cmd: sel(a.action), Fn: func(self objc.ID, cmd objc.SEL, sender objc.ID) {
			if ap := viewApp(self); ap != nil {
				ap.enterCallback()
				defer ap.leaveCallback()
			}
			if !contentViewFocused(self) {
				send(send(self, "nextResponder"), "tryToPerform:with:", cmd, sender)
				return
			}
			if w := viewWindow(self); w != nil && w.live() {
				w.h.Key(ev)
			}
		}})
	}
	return methods
}

// editActions are the Edit menu role actions the content view answers, with
// the macOS key chord each one reports to the ui.
var editActions = []struct {
	action string
	key    string
	mods   platform.Modifiers
}{
	{"undo:", "z", platform.ModCmd},
	{"redo:", "z", platform.ModCmd | platform.ModShift},
	{"cut:", "x", platform.ModCmd},
	{"copy:", "c", platform.ModCmd},
	{"paste:", "v", platform.ModCmd},
	{"selectAll:", "a", platform.ModCmd},
}

// contentViewFocused reports whether self is the content view of a live
// window and that window's first responder.
func contentViewFocused(self objc.ID) bool {
	w := viewWindow(self)
	return w != nil && w.live() && send(w.nsWindow, "firstResponder") == self
}

// validateInChain validates a menu item the way AppKit would have without
// the content view: by the first responder from r upwards that implements
// the item's action.
func validateInChain(r, item objc.ID) bool {
	action := objc.SEL(send(item, "action"))
	for ; r != 0; r = send(r, "nextResponder") {
		if !sendBool(r, "respondsToSelector:", action) {
			continue
		}
		if sendBool(r, "respondsToSelector:", sel("validateMenuItem:")) {
			return sendBool(r, "validateMenuItem:", item)
		}
		return true
	}
	return false
}

type notificationIMP = func(self objc.ID, _ objc.SEL, notification objc.ID)

func windowIMP(fn func(w *window, arg objc.ID)) notificationIMP {
	return func(self objc.ID, _ objc.SEL, arg objc.ID) {
		if w := delegateWindow(self); w != nil {
			if a := w.app; a != nil {
				a.enterCallback()
				defer a.leaveCallback()
			}
			fn(w, arg)
		}
	}
}

func windowDelegateMethods() []objc.MethodDef {
	return []objc.MethodDef{
		{Cmd: sel("windowShouldClose:"), Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) bool {
			if w := delegateWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				return w.shouldClose()
			}
			return true
		}},
		{Cmd: sel("windowWillClose:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.teardown() })},
		{Cmd: sel("windowWillStartLiveResize:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.startLiveResize() })},
		{Cmd: sel("windowDidEndLiveResize:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.endLiveResize() })},
		{Cmd: sel("windowDidResize:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.handleResize() })},
		{Cmd: sel("windowDidChangeBackingProperties:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.handleResize() })},
		{Cmd: sel("windowDidChangeScreen:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.handleScreenChanged() })},
		{Cmd: sel("windowShouldZoom:toFrame:"), Fn: func(self objc.ID, _ objc.SEL, _ objc.ID, newFrame nsRect) bool {
			if w := delegateWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				return w.shouldZoom(newFrame)
			}
			return true
		}},
		{Cmd: sel("observeValueForKeyPath:ofObject:change:context:"), Fn: observeWindowValue},
		{Cmd: sel("titleBarFrameChanged:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.scheduleTitleBarUpdate() })},
		{Cmd: sel("windowDidMove:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.handleWindowMoved() })},
		{Cmd: sel("windowDidChangeOcclusionState:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.occlusionChanged() })},
		{Cmd: sel("windowDidMiniaturize:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.didMiniaturize() })},
		{Cmd: sel("windowDidDeminiaturize:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.didDeminiaturize() })},
		{Cmd: sel("windowDidBecomeKey:"), Fn: windowIMP(func(w *window, _ objc.ID) {
			w.updateSecureInput(w.viewFocused())
			w.reportFocus(true)
			w.wakeForOcclusion()
			if theApp != nil {
				theApp.checkSystemPreferencesChanged()
			}
		})},
		{Cmd: sel("windowDidResignKey:"), Fn: windowIMP(func(w *window, _ objc.ID) {
			wasOpen := !w.hidden
			var resignOnTray bool
			var resignEvent objc.ID
			if w.panel != nil && wasOpen {
				resignOnTray, resignEvent = w.panel.resignFromTrayButton()
			}
			w.saveTitleBarMouseDown(0)
			w.endComposition()
			w.updateSecureInput(false)
			w.reportFocus(false)
			if w.panel != nil && wasOpen && w.hidden && resignOnTray {
				w.panel.armSuppressToggle(resignEvent)
			}
		})},
		// Full-screen transitions, tracked for Hide and geometry state (see window.Hide).
		{Cmd: sel("window:willUseFullScreenContentSize:"), Fn: func(self objc.ID, _ objc.SEL, _ objc.ID, proposed nsSize) nsSize {
			if w := delegateWindow(self); w != nil {
				if a := w.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				return w.willUseFullScreenContentSize(proposed)
			}
			return proposed
		}},
		{Cmd: sel("windowWillEnterFullScreen:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.willEnterFullScreen() })},
		{Cmd: sel("windowWillExitFullScreen:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.willExitFullScreen() })},
		{Cmd: sel("windowDidEnterFullScreen:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.fullScreenEntered() })},
		{Cmd: sel("windowDidExitFullScreen:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.fullScreenExited() })},
		// A failed enter ends where it started, out of full screen.
		{Cmd: sel("windowDidFailToEnterFullScreen:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.fullScreenEnterFailed() })},
		{Cmd: sel("windowDidFailToExitFullScreen:"), Fn: windowIMP(func(w *window, _ objc.ID) { w.fullScreenExitFailed() })},
		{Cmd: sel("displayLinkTick:"), Fn: windowIMP(func(w *window, _ objc.ID) { withPool(w.linkTick) })},
		{Cmd: sel("frameTimerFired:"), Fn: windowIMP(func(w *window, _ objc.ID) { withPool(w.timerFired) })},
	}
}

func appDelegateMethods() []objc.MethodDef {
	return []objc.MethodDef{
		{Cmd: sel("applicationDidBecomeActive:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			platform.NoteExternalEvent(platform.ExternalEventAppLifecycle)
			if a := mainApp(); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
				a.wakeOccludedWindows()
				a.checkSystemPreferencesChanged()
			}
		}},
		{Cmd: sel("applicationWillResignActive:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			if a := mainApp(); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
				a.cancelPointerStreams()
			}
		}},
		{Cmd: sel("activeSpaceDidChange:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			platform.NoteExternalEvent(platform.ExternalEventVisibility)
			if a := theApp; a != nil {
				if isMainThread() {
					a.enterCallback()
					defer a.leaveCallback()
					a.wakeOccludedWindows()
				} else {
					a.Post(a.wakeOccludedWindows)
				}
			}
		}},
		{Cmd: sel("applicationDidFinishLaunching:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			if a := mainApp(); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
				withPool(a.didFinishLaunching)
			}
		}},
		// A user quit (Cmd-Q, Dock, MenuItemRoleQuit) never lets AppKit
		// call exit(): the app handler decides (and calls Quit to accept);
		// without one Run stops, so Go code after Run still executes.
		// Logout/shutdown/restart terminate immediately: cancelling would
		// abort the user's logout.
		{Cmd: sel("applicationShouldTerminate:"), Fn: func(objc.ID, objc.SEL, objc.ID) uint64 {
			if systemTermination() {
				return 1 // NSTerminateNow
			}
			if theApp == nil {
				return 0
			}
			if isMainThread() {
				theApp.enterCallback()
				defer theApp.leaveCallback()
			}
			if h := theApp.appHandler; h != nil {
				h.QuitRequested()
			} else {
				theApp.Quit()
			}
			return 0 // NSTerminateCancel
		}},
		// Only reached after NSTerminateNow (logout): the process exits when
		// this returns.
		{Cmd: sel("applicationWillTerminate:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			if theApp == nil {
				return
			}
			if isMainThread() {
				theApp.enterCallback()
				defer theApp.leaveCallback()
			}
			if theApp.appHandler != nil {
				theApp.appHandler.Terminate()
			}
			theApp.WatchScrollbarPreference(nil)
			theApp.flushClipboard()
		}},
		// YES lets AppKit apply its default behavior.
		{Cmd: sel("applicationShouldHandleReopen:hasVisibleWindows:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, hasVisibleWindows bool) bool {
			if a := mainApp(); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
				if a.appHandler != nil && a.appHandler.Reopen(hasVisibleWindows) {
					return false
				}
			}
			return true
		}},
		{Cmd: sel("application:openURLs:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, urls objc.ID) {
			if theApp == nil || theApp.activationHandler == nil || urls == 0 {
				return
			}
			if isMainThread() {
				theApp.enterCallback()
				defer theApp.leaveCallback()
			}
			count := int(send(urls, "count"))
			var filePaths []string
			var customURLs []string
			for i := 0; i < count; i++ {
				u := send(urls, "objectAtIndex:", uint64(i))
				if u == 0 {
					continue
				}
				if sendBool(u, "isFileURL") {
					if p := goString(send(u, "path")); p != "" {
						filePaths = append(filePaths, p)
					}
				} else if raw := goString(send(u, "absoluteString")); raw != "" {
					customURLs = append(customURLs, raw)
				}
			}
			if len(filePaths) > 0 {
				theApp.activationHandler(platform.ActivationPayload{
					Kind:  platform.ActivationFiles,
					Paths: filePaths,
				})
			}
			for _, raw := range customURLs {
				theApp.activationHandler(platform.ActivationPayload{
					Kind: platform.ActivationURL,
					URL:  raw,
				})
			}
		}},
		{Cmd: sel("applicationSupportsSecureRestorableState:"), Fn: func(objc.ID, objc.SEL, objc.ID) bool { return true }},
		// Key-value observation of NSApp.effectiveAppearance (WatchAppearance).
		{Cmd: sel("observeValueForKeyPath:ofObject:change:context:"), Fn: observeAppearance},
		{Cmd: sel("accessibilityDisplayOptionsDidChange:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			platform.NoteExternalEvent(platform.ExternalEventSystemPref)
			if a := theApp; a != nil {
				a.Post(a.handleAppearanceOrPrefsChange)
			}
		}},
		{Cmd: sel("systemColorsDidChange:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			platform.NoteExternalEvent(platform.ExternalEventSystemPref)
			if a := theApp; a != nil {
				a.Post(a.checkSystemPreferencesChanged)
			}
		}},
		{Cmd: sel("userDefaultsDidChange:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			platform.NoteExternalEvent(platform.ExternalEventSystemPref)
			if a := theApp; a != nil {
				a.Post(a.checkSystemPreferencesChanged)
			}
		}},
		{Cmd: sel("screenParametersDidChange:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			platform.NoteExternalEvent(platform.ExternalEventSystemPref)
			if a := theApp; a != nil {
				if isMainThread() {
					a.invalidateDisplayCache()
				}
				a.Post(a.handleScreenParametersChanged)
			}
		}},
		// NSCurrentLocaleDidChangeNotification (WatchLocale).
		{Cmd: sel("currentLocaleDidChange:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			platform.NoteExternalEvent(platform.ExternalEventSystemPref)
			if a := theApp; a != nil {
				a.Post(a.reportLocaleChange)
			}
		}},
		{Cmd: sel("preferredScrollerStyleDidChange:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			platform.NoteExternalEvent(platform.ExternalEventSystemPref)
			if a := theApp; a != nil {
				a.Post(a.reportScrollbarPreferenceChange)
			}
		}},
	}
}

func menuTargetMethods() []objc.MethodDef {
	return []objc.MethodDef{
		{Cmd: sel("ambiMenuItemSelected:"), Fn: func(_ objc.ID, _ objc.SEL, item objc.ID) {
			if a := mainApp(); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
				a.menuItemSelected(item)
			}
		}},
		{Cmd: sel("validateMenuItem:"), Fn: func(_ objc.ID, _ objc.SEL, item objc.ID) bool {
			if a := mainApp(); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
				return a.validateMenuItem(item)
			}
			return false
		}},
		{Cmd: sel("ambiMenuTrackingBegan:"), Fn: func(_ objc.ID, _ objc.SEL, notification objc.ID) {
			if a := mainApp(); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
				a.menuTrackingChanged(notification, true)
			}
		}},
		{Cmd: sel("ambiMenuTrackingEnded:"), Fn: func(_ objc.ID, _ objc.SEL, notification objc.ID) {
			if a := mainApp(); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
				a.menuTrackingChanged(notification, false)
			}
		}},
		{Cmd: sel("ambiFlushPendingMenus:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {
			if a := mainApp(); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
				a.flushPendingMenus()
			}
		}},
	}
}

// pasteboardOwnerMethods are the NSPasteboard owner callbacks for the
// clipboard image promise (clipboard_darwin.go).
func pasteboardOwnerMethods() []objc.MethodDef {
	return []objc.MethodDef{
		{Cmd: sel("pasteboard:provideDataForType:"), Fn: func(_ objc.ID, _ objc.SEL, pb, typ objc.ID) {
			if a := mainApp(); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
				withPool(func() { a.provideClipboardData(pb, typ) })
			}
		}},
		{Cmd: sel("pasteboardChangedOwner:"), Fn: func(_ objc.ID, _ objc.SEL, pb objc.ID) {
			if a := theApp; a != nil {
				a.Post(func() { a.clipboardOwnerChanged(pb) })
			}
		}},
	}
}

func trayTargetMethods() []objc.MethodDef {
	return []objc.MethodDef{
		// The status item button's action (TraySpec.Activate).
		{Cmd: sel("trayClicked:"), Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
			if t := targetTray(self); t != nil {
				if a := t.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
					withPool(func() { t.clicked(send(a.nsApp, "currentEvent")) })
				}
			}
		}},
		{Cmd: sel("trayOpenMenu:"), Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
			if t := targetTray(self); t != nil {
				if a := t.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				withPool(t.openMenuNow)
			}
		}},
		{Cmd: sel("trayItemSelected:"), Fn: func(self objc.ID, _ objc.SEL, item objc.ID) {
			if t := targetTray(self); t != nil {
				if a := t.app; a != nil {
					a.enterCallback()
					defer a.leaveCallback()
				}
				withPool(func() { t.itemSelected(item) })
			}
		}},
	}
}

// sharingDelegateMethods implement NSSharingServicePickerDelegate and
// NSSharingServiceDelegate for Window.Share (ADR-083 stage 4).
func sharingDelegateMethods() []objc.MethodDef {
	return []objc.MethodDef{
		{Cmd: sel("sharingServicePicker:delegateForSharingService:"), Fn: func(self objc.ID, _ objc.SEL, _, _ objc.ID) objc.ID {
			return self
		}},
		{Cmd: sel("sharingServicePicker:didChooseSharingService:"), Fn: func(self objc.ID, _ objc.SEL, _, service objc.ID) {
			onShareMain(func(a *app) { a.sharePickerChose(self, service) })
		}},
		{Cmd: sel("sharingService:didShareItems:"), Fn: func(self objc.ID, _ objc.SEL, _, _ objc.ID) {
			onShareMain(func(a *app) { a.finishShareForDelegate(self, nil) })
		}},
		{Cmd: sel("sharingService:didFailToShareItems:error:"), Fn: func(self objc.ID, _ objc.SEL, _, _, nsErr objc.ID) {
			err := sharingServiceError(nsErr)
			onShareMain(func(a *app) { a.finishShareForDelegate(self, err) })
		}},
		{Cmd: sel("sharingService:sourceWindowForShareItems:sharingContentScope:"), Fn: func(self objc.ID, _ objc.SEL, _, _ objc.ID, _ uintptr) objc.ID {
			if a := mainApp(); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
				return a.shareSourceWindow(self)
			}
			return 0
		}},
	}
}

// onShareMain runs fn on the main thread, where share sessions live.
func onShareMain(fn func(a *app)) {
	a := theApp
	if a == nil {
		return
	}
	if isMainThread() {
		a.enterCallback()
		defer a.leaveCallback()
		fn(a)
		return
	}
	a.Post(func() { fn(a) })
}
