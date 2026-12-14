//go:build darwin && !ios && arm64

package darwin

import (
	"testing"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// isSecureEventInputEnabled is HIToolbox's IsSecureEventInputEnabled, or
// nil when it cannot be loaded.
func isSecureEventInputEnabled() func() bool {
	lib, err := purego.Dlopen("/System/Library/Frameworks/Carbon.framework/Carbon", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil
	}
	var fn func() bool
	purego.RegisterLibFunc(&fn, lib, "IsSecureEventInputEnabled")
	return fn
}

// A password field (ADR-022) gets what NSSecureTextField gives its editor:
// secure keyboard input while it is focused in the key window, Roman input
// sources only, and no text for input methods to read back.
func TestGUIDrawnSecureField(t *testing.T) {
	requireVisibleGUI(t)
	loadTextInputTest()
	rec := &recorder{doc: &fakeDoc{text: "s3cret", caret: 6, x: 20, y: 40}}
	w := openWindow(t, platform.WindowOptions{Title: "ambi drawn secure field", Width: 360, Height: 200}, rec)
	secure := drawnInput("pw")
	secure.Secure = true
	secureInputFn := isSecureEventInputEnabled()
	if secureInputFn == nil {
		t.Fatal("IsSecureEventInputEnabled unavailable")
	}
	type state struct {
		key, secureInput, roman, readable bool
	}
	read := func() (s state) {
		loadSecureInput()
		s.key = sendBool(w.nsWindow, "isKeyWindow")
		s.secureInput = secureInputFn()
		ctx := msgSuperRetID(&objcSuper{receiver: w.view, class: clsView}, sel("inputContext"))
		if locales := send(ctx, "allowedInputSourceLocales"); locales != 0 && romanLocale != 0 {
			s.roman = send(locales, "count") == 1 && sendBool(send(locales, "firstObject"), "isEqualToString:", romanLocale)
		}
		s.readable = tiSubstring(w.view, sel(selSubstring), nsRange{Length: 2}, nil) != 0
		return s
	}
	check := func(step string, got state, secureInput, roman, readable bool) {
		t.Helper()
		if got.roman != roman || got.readable != readable {
			t.Errorf("%s: Roman input sources only %v (want %v), readable by input methods %v (want %v)",
				step, got.roman, roman, got.readable, readable)
		}
		if !got.key {
			t.Errorf("%s: lost key window during secure input check", step)
		}
		if got.secureInput != secureInput {
			t.Errorf("%s: secure keyboard input %v, want %v", step, got.secureInput, secureInput)
		}
	}
	waitForKeyWindow(t, w)
	var focused, resigned, refocused, plain, again state
	onMain(t, func() {
		w.SetTextInput(secure)
		focused = read()
		send(w.nsWindow, "makeFirstResponder:", objc.ID(0))
		resigned = read()
		send(w.nsWindow, "makeFirstResponder:", w.view)
		refocused = read()
		w.SetTextInput(drawnInput("name"))
		plain = read()
		w.SetTextInput(secure)
		again = read()
	})
	check("password field", focused, true, true, false)
	check("content view resigned", resigned, false, true, false)
	check("content view focused again", refocused, true, true, false)
	check("plain field", plain, false, false, true)
	check("password field again", again, true, true, false)

	// Closing the window ends secure keyboard input.
	var after bool
	onMain(t, func() { w.Close() })
	onMain(t, func() { after = secureInputFn() })
	if after {
		t.Error("secure keyboard input still on after the window closed")
	}
}
