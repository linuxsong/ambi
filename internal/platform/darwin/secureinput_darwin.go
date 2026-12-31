//go:build darwin && !ios && arm64

package darwin

import (
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// Password fields are Drawn too (ADR-022). They get what NSSecureTextField
// gives its editor, the way WebKit does it for password inputs
// (WebViewImpl::updateSecureInputState):
//   - while one is focused in the key window, HIToolbox's secure event input
//     keeps other processes from reading the keystrokes;
//   - while one is focused at all, the content view's input context allows
//     Roman input sources only, so no input method sees the password;
//   - input methods cannot read its text back
//     (attributedSubstringForProposedRange:actualRange: returns nil).

const pathCarbon = "/System/Library/Frameworks/Carbon.framework/Carbon"

var (
	secureOnce sync.Once
	// HIToolbox's EnableSecureEventInput and DisableSecureEventInput, nil
	// when they cannot be loaded.
	secureEnable, secureDisable func() int32
	romanLocale                 objc.ID // NSAllRomanInputSourcesLocaleIdentifier
)

// loadSecureInput binds the secure input functions on first use: Carbon
// is not loaded for applications without password fields.
func loadSecureInput() {
	secureOnce.Do(func() {
		if lib, err := purego.Dlopen(pathCarbon, purego.RTLD_NOW|purego.RTLD_GLOBAL); err == nil {
			enable, err1 := purego.Dlsym(lib, "EnableSecureEventInput")
			disable, err2 := purego.Dlsym(lib, "DisableSecureEventInput")
			if err1 == nil && err2 == nil {
				purego.RegisterFunc(&secureEnable, enable)
				purego.RegisterFunc(&secureDisable, disable)
			}
		}
		if lib, err := purego.Dlopen(pathAppKit, purego.RTLD_NOW|purego.RTLD_GLOBAL); err == nil {
			if p, err := loadPointer(lib, "NSAllRomanInputSourcesLocaleIdentifier"); err == nil {
				romanLocale = objc.ID(p)
			}
		}
	})
}

// updateSecureInput turns secure keyboard input on while a Drawn password
// field is focused, the content view is first responder (focused) and the
// window is key, and off otherwise. A window enables it at most once: the
// system counts enables per process.
func (w *window) updateSecureInput(focused bool) {
	on := focused && !w.closed && w.ime.drawn && w.ime.secure && sendBool(w.nsWindow, "isKeyWindow")
	if on == w.secureInput {
		return
	}
	loadSecureInput()
	if secureEnable == nil {
		return
	}
	if on {
		secureEnable()
	} else {
		secureDisable()
	}
	w.secureInput = on
}

// viewFocused reports whether the content view is first responder.
func (w *window) viewFocused() bool {
	return send(w.nsWindow, "firstResponder") == w.view
}

// restrictInputSources allows Roman input sources only (on) or every input
// source in the content view's input context. It takes NSView's context
// directly: the view's inputContext answers nil while no Drawn field is
// focused.
func (w *window) restrictInputSources(on bool) {
	if w.view == 0 {
		return
	}
	loadSecureInput()
	ctx := msgSuperRetID(&objcSuper{receiver: w.view, class: clsView}, sel("inputContext"))
	if ctx == 0 || on && romanLocale == 0 {
		return
	}
	var locales objc.ID
	if on {
		locales = send(class("NSArray"), "arrayWithObject:", romanLocale)
	}
	send(ctx, "setAllowedInputSourceLocales:", locales)
}
