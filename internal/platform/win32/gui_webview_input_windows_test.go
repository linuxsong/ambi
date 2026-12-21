//go:build windows

package win32

import (
	"fmt"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestGUIWebViewFocusAndKeyboard(t *testing.T) {
	requireWebView2(t)
	server := webPage(`<title>Keyboard</title><input id="field" value="copy me"><script>
		addEventListener("contextmenu", e => e.preventDefault());
		addEventListener("keydown", e => window.ambi.postMessage(e.key));
		addEventListener("input", e => window.ambi.postMessage(e.target.value));
	</script>`)
	defer server.Close()
	runHarness(t, func(h *harness) {
		rec := &webViewRecorder{}
		var menuSelect func(string)
		h.do(func() {
			h.p.SetMenus([]platform.Menu{{Title: "File", Items: []platform.MenuItem{
				{ID: "open", Title: "Open"},
				{ID: "blur", Title: "Blur"},
			}}}, func(id string) {
				if menuSelect != nil {
					menuSelect(id)
				}
			})
		})
		w := webViewTestWindow(h, rec)
		otherRec := &recorder{}
		other := h.open(platform.WindowOptions{Width: 200, Height: 120}, otherRec)
		h.place(w, 60, 60)
		h.place(other, 640, 80)
		h.activate(w)
		h.useLayout(layoutUS)
		spec := webViewTestSpec("web")
		h.do(func() { w.SyncHosts([]platform.HostSpec{spec}) })
		webLoad(h, w, rec, spec.ID, server.URL+"/")
		field, gpu := h.screen(w, spec.Rect.X+20, spec.Rect.Y+16), h.screen(w, 240, 200)
		click := func(pt point) {
			h.moveTo(pt)
			h.click(platform.PointerButtonPrimary)
		}
		focused := func() bool {
			focus := call(procWebGetFocus)
			return holdsForeground(w) && w.webFocused != nil && w.webMenuFocus == menuWebFocusIdle &&
				focus != w.webFocused.container && w.webFocused.ownsFocus(focus)
		}
		click(field)
		h.waitFor("native WebView focus in", func() bool {
			return focused() && rec.saw(platform.WebViewEventFocusIn, nil)
		}, rec.dump)
		h.do(func() {
			spec.Focus = true
			w.SyncHosts([]platform.HostSpec{spec})
			rec.focus, rec.events = nil, nil
		})
		h.activate(other)
		h.waitFor("top-level window lost focus", func() bool {
			return slices.Contains(rec.focus, false) && !rec.saw(platform.WebViewEventFocusOut, nil)
		}, rec.dump)
		h.activate(w)
		h.waitFor("reactivation restores WebView focus", focused, rec.dump)

		h.do(func() { rec.consume = map[string]bool{"o": true}; rec.keys = nil })
		h.send(keyInput(vkLControl, true), keyInput('O', true))
		h.waitFor("Ctrl+O reaches the application", func() bool {
			return slices.ContainsFunc(rec.keys, func(ev platform.KeyEvent) bool {
				return ev.Down && ev.Key == "o" && ev.Mods&platform.ModCtrl != 0
			})
		}, func() string { return fmt.Sprint(keyLog(rec.keys)) })
		h.send(keyInput('O', false), keyInput(vkLControl, false))
		h.waitFor("Ctrl+O release reaches the application", func() bool {
			return slices.ContainsFunc(rec.keys, func(ev platform.KeyEvent) bool { return !ev.Down && ev.Key == "o" })
		})
		h.do(func() {
			if rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool { return ev.Data == "o" }) {
				t.Error("handled Ctrl+O reached the page")
			}
		})

		h.press(vkEscape)
		h.press(vkF5)
		h.waitFor("plain Escape and F5 reach the page", func() bool {
			return rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool { return ev.Data == "Escape" }) &&
				rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool { return ev.Data == "F5" })
		}, rec.dump)
		if ev := webEvalEvent(h, w, rec, spec.ID, `document.querySelector("input").select(); true`, 21); ev.Err != nil {
			t.Errorf("select page input: %v", ev.Err)
		}
		h.send(keyInput(vkLControl, true), keyInput('C', true))
		h.waitFor("Ctrl+C copies from WebView2", func() bool {
			text, ok := h.p.ReadClipboard()
			return ok && text == "copy me"
		})
		h.send(keyInput('C', false), keyInput(vkLControl, false))
		h.do(func() { h.p.WriteClipboard("pasted into WebView2") })
		h.send(keyInput(vkLControl, true), keyInput('V', true))
		h.waitFor("Ctrl+V pastes into WebView2", func() bool {
			return rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool {
				return ev.Data == "pasted into WebView2"
			})
		}, rec.dump)
		h.send(keyInput('V', false), keyInput(vkLControl, false))
		h.do(func() {
			if slices.ContainsFunc(rec.keys, func(ev platform.KeyEvent) bool { return ev.Key == "escape" || ev.Key == "f5" }) {
				t.Error("plain Escape or F5 reached the application")
			}
		})

		h.press(vkTab)
		h.waitFor("Tab boundary", func() bool {
			return rec.saw(platform.WebViewEventFocusOut, func(ev platform.WebViewEvent) bool { return ev.Delta == 1 })
		}, rec.dump)
		h.do(func() {
			spec.Focus = false
			w.SyncHosts([]platform.HostSpec{spec})
			spec.Focus = true
			w.SyncHosts([]platform.HostSpec{spec})
			rec.events = nil
		})
		h.waitFor("HostSpec.Focus enters the WebView", focused)
		h.send(keyInput(vkLControl, true), keyInput(vkLShift, true), keyInput(vkTab, true))
		h.waitFor("Ctrl+Shift+Tab leaves the WebView", func() bool {
			return rec.saw(platform.WebViewEventFocusOut, func(ev platform.WebViewEvent) bool { return ev.Delta == -1 })
		}, rec.dump)
		h.send(keyInput(vkTab, false), keyInput(vkLShift, false), keyInput(vkLControl, false))

		h.do(func() {
			spec.Focus = false
			w.SyncHosts([]platform.HostSpec{spec})
			rec.events = nil
		})
		click(field)
		h.waitFor("click enters WebView again", focused)
		click(gpu)
		h.waitFor("click returns focus to the GPU UI", func() bool {
			return call(procWebGetFocus) == w.hwnd &&
				rec.saw(platform.WebViewEventFocusOut, func(ev platform.WebViewEvent) bool { return ev.Delta == 0 })
		}, rec.dump)

		for _, item := range []struct {
			vk   uint16
			mods []uint16
			name string
		}{
			{vkLMenu, nil, "Alt"}, {vkF10, nil, "F10"}, {'F', []uint16{vkLMenu}, "Alt+F"},
		} {
			click(field)
			h.waitFor("WebView focus before "+item.name, focused)
			h.do(func() { rec.events = nil })
			h.press(item.vk, item.mods...)
			h.waitFor(item.name+" enters the native menu", func() bool {
				return h.p.menuWindow == w && h.menuMode()
			}, rec.dump, h.threadState)
			if item.name == "Alt+F" {
				h.waitWindow("Alt+F File popup", classMenu, 0)
				h.press(vkEscape)
				h.waitFor("File popup closes", func() bool { return h.threadWindow(classMenu, 0) == 0 }, h.threadState)
			}
			if h.menuMode() {
				h.press(vkEscape)
			}
			h.waitFor(item.name+" menu exits", func() bool { return !h.menuMode() }, rec.dump, h.threadState)
			h.waitFor(item.name+" restores WebView focus", focused, rec.dump, h.threadState)
			h.do(func() {
				if rec.saw(platform.WebViewEventFocusOut, nil) {
					t.Errorf("%s menu round-trip emitted WebViewEventFocusOut: %s", item.name, rec.dump())
				}
			})
		}
		h.do(func() { rec.events, rec.keys = nil, nil })
		h.press(vkEscape)
		h.press('F')
		h.press(vkF1 + 5)
		h.waitFor("plain Escape and F reach WebView after Alt+F menu closes", func() bool {
			return rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool {
				return ev.Data == "Escape"
			}) && rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool {
				return ev.Data == "f"
			}) && rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool {
				return ev.Data == "F6"
			})
		}, rec.dump)
		h.do(func() {
			if slices.ContainsFunc(rec.keys, func(ev platform.KeyEvent) bool { return ev.Key == "f" }) {
				t.Errorf("plain F leaked to application after Alt+F menu: %v", keyLog(rec.keys))
			}
		})
		keepTrace()

		// 1. No-op menu command returns focus to WebView without FocusOut or extra frame.
		click(field)
		h.waitFor("WebView focus before no-op command", focused)
		var menuCalls []string
		h.do(func() {
			rec.events, rec.frames = nil, nil
			menuSelect = func(id string) { menuCalls = append(menuCalls, id) }
		})
		h.press('F', vkLMenu)
		h.waitWindow("Alt+F File popup for no-op", classMenu, 0)
		h.press(vkHome)
		h.press(vkReturn)
		h.waitFor("no-op menu command finishes and restores WebView focus", func() bool {
			return !h.menuMode() && focused() && slices.Equal(menuCalls, []string{"open"})
		}, rec.dump, h.threadState)
		h.do(func() {
			if rec.saw(platform.WebViewEventFocusOut, nil) || len(rec.frames) != 0 {
				t.Errorf("no-op command emitted FocusOut or requested frame: frames=%d %s", len(rec.frames), rec.dump())
			}
		})

		// 2. Menu command changing HostSpec.Focus moves focus out to host HWND without snap-back.
		menuCalls = nil
		h.do(func() {
			rec.events = nil
			menuSelect = func(id string) {
				menuCalls = append(menuCalls, id)
				spec.Focus = true
				w.SyncHosts([]platform.HostSpec{spec})
				spec.Focus = false
				w.SyncHosts([]platform.HostSpec{spec})
			}
		})
		h.press('F', vkLMenu)
		h.waitWindow("Alt+F File popup for blur command", classMenu, 0)
		h.press(vkHome)
		h.press(vkDown)
		h.press(vkReturn)
		h.waitFor("blur menu command returns focus to host HWND", func() bool {
			return !h.menuMode() && w.webFocused == nil && w.webMenuFocus == menuWebFocusIdle &&
				call(procWebGetFocus) == w.hwnd && w.focused && slices.Equal(menuCalls, []string{"blur"}) &&
				rec.saw(platform.WebViewEventFocusOut, nil)
		}, rec.dump, h.threadState)
		h.do(func() { menuSelect = nil })

		// 3. Outside click and cross-window foreground switch end Borrowed and reactivate cleanly.
		click(field)
		h.waitFor("WebView focus before outside cancel", focused)
		h.do(func() { rec.events, otherRec.pointers = nil, nil })
		h.press('F', vkLMenu)
		h.waitFor("Alt+F File popup for outside cancel", func() bool {
			return h.p.menuWindow == w && h.menuMode() && h.threadWindow(classMenu, 0) != 0
		}, rec.dump, h.threadState)
		h.moveTo(h.screen(other, 100, 60))
		h.click(platform.PointerButtonPrimary)
		h.waitFor("outside click exits menu and activates other without WebViewEventFocusOut", func() bool {
			return !h.menuMode() && w.webMenuFocus == menuWebFocusIdle &&
				holdsForeground(other) && !w.focused && w.webFocused != nil &&
				slices.ContainsFunc(otherRec.pointers, func(ev platform.PointerEvent) bool { return ev.Phase == platform.PointerUp })
		}, rec.dump, h.threadState)
		h.do(func() {
			if rec.saw(platform.WebViewEventFocusOut, nil) {
				t.Errorf("outside menu click emitted WebViewEventFocusOut: %s", rec.dump())
			}
		})
		h.activate(w)
		h.waitFor("WebView focus active before cross-window menu cancel", focused, rec.dump, h.threadState)
		h.do(func() { rec.events = nil })
		h.press('F', vkLMenu)
		h.waitFor("Alt+F File popup for cross-window switch", func() bool {
			return h.p.menuWindow == w && h.menuMode() && h.threadWindow(classMenu, 0) != 0
		}, rec.dump, h.threadState)
		h.activate(other)
		h.waitFor("activating other exits menu without WebViewEventFocusOut", func() bool {
			return !h.menuMode() && w.webMenuFocus == menuWebFocusIdle &&
				holdsForeground(other) && !w.focused && w.webFocused != nil
		}, rec.dump, h.threadState)
		h.do(func() {
			if rec.saw(platform.WebViewEventFocusOut, nil) {
				t.Errorf("cross-window menu switch emitted WebViewEventFocusOut: %s", rec.dump())
			}
		})
		h.activate(w)
		h.waitFor("reactivating w after cross-window menu cancel restores WebView focus", focused, rec.dump, h.threadState)

		// 4. Late F UP after Alt+F menu closes and late Alt UP on parent HWND after Alt+O.
		h.do(func() { rec.keys, rec.events = nil, nil })
		h.send(keyInput(vkLMenu, true), keyInput('F', true))
		h.waitFor("Alt+F File popup for late F release", func() bool {
			return h.p.menuWindow == w && h.menuMode() && h.threadWindow(classMenu, 0) != 0
		}, rec.dump, h.threadState)
		h.send(keyInput(vkLMenu, false))
		h.press(vkEscape)
		h.waitFor("File popup closes before late F UP", func() bool { return h.threadWindow(classMenu, 0) == 0 }, h.threadState)
		if h.menuMode() {
			h.press(vkEscape)
		}
		h.waitFor("Alt+F menu exits while F still held", func() bool { return !h.menuMode() && focused() }, rec.dump, h.threadState)
		click(gpu)
		h.waitFor("GPU click before late F UP", func() bool { return call(procWebGetFocus) == w.hwnd }, rec.dump, h.threadState)
		h.send(keyInput('F', false))
		h.waitFor("late F UP delivered cleanly after menu exit", func() bool {
			return slices.ContainsFunc(rec.keys, func(ev platform.KeyEvent) bool { return !ev.Down && ev.Key == "f" })
		}, func() string { return fmt.Sprint(keyLog(rec.keys)) })
		click(field)
		h.waitFor("WebView focus before late Alt UP", focused, rec.dump, h.threadState)
		h.do(func() {
			rec.consume = map[string]bool{"o": true}
			rec.keys = nil
		})
		h.send(keyInput(vkLMenu, true), keyInput('O', true))
		h.waitFor("Alt+O down handled", func() bool {
			return slices.ContainsFunc(rec.keys, func(ev platform.KeyEvent) bool { return ev.Down && ev.Key == "o" })
		})
		click(gpu)
		h.waitFor("GPU click before late Alt UP", func() bool { return call(procWebGetFocus) == w.hwnd })
		h.send(keyInput('O', false), keyInput(vkLMenu, false))
		h.do(func() { rec.consume = nil })
		h.sentinel(&rec.recorder)
		h.do(func() {
			if h.menuMode() || len(w.webKeys) != 0 || slices.ContainsFunc(rec.keys, func(ev platform.KeyEvent) bool { return ev.Key == "alt" }) {
				t.Errorf("late Alt UP on parent triggered menu or left key state: menu=%v webKeys=%+v keys=%v", h.menuMode(), w.webKeys, keyLog(rec.keys))
			}
		})

		// 5. Shift+F10 releasing Shift before F10 inside WebView2 must not open native menu.
		click(field)
		h.waitFor("WebView focus before Shift+F10", focused, rec.dump, h.threadState)
		h.do(func() { rec.events = nil })
		h.send(keyInput(vkLShift, true), keyInput(vkF10, true))
		h.waitFor("Shift+F10 down processed while Shift held", func() bool {
			return rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool { return ev.Data == "F10" })
		}, rec.dump, h.threadState)
		h.send(keyInput(vkLShift, false), keyInput(vkF10, false))
		h.press(vkF1 + 5)
		h.waitFor("F6 reaches WebView after Shift+F10 without opening menu", func() bool {
			return rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool { return ev.Data == "F6" })
		}, rec.dump, h.threadState)
		h.do(func() {
			if h.menuMode() || h.p.menuWindow != nil {
				t.Errorf("Shift+F10 with early Shift release opened native menu: menu=%v window=%v", h.menuMode(), h.p.menuWindow)
			}
		})

		var pointers int
		h.do(func() {
			spec.Disabled = true
			w.SyncHosts([]platform.HostSpec{spec})
			pointers = len(rec.pointers)
		})
		click(field)
		h.waitFor("disabled WebView passes pointer input to Ambi", func() bool {
			return !focused() && slices.ContainsFunc(rec.pointers[pointers:], func(ev platform.PointerEvent) bool {
				return ev.Phase == platform.PointerDown
			})
		})
	})
}

func TestGUIMinimizedMenuBarAndAltSpace(t *testing.T) {
	runHarness(t, func(h *harness) {
		h.useLayout(layoutUS)
		h.do(func() {
			h.p.SetMenus([]platform.Menu{{Title: "File", Items: []platform.MenuItem{{ID: "open", Title: "Open"}}}}, nil)
		})
		anchor := h.open(platform.WindowOptions{Title: "Anchor", Width: 200, Height: 120}, &recorder{})
		w := h.open(platform.WindowOptions{Title: "Minimized Menu", Width: 260, Height: 160, Resizable: true}, &recorder{})
		h.place(anchor, 40, 40)
		h.place(w, 300, 40)
		h.activate(w)

		// Visible foreground HWND with menuHolds > 0 (and p.menuWindow == nil) blocks reentrant menu commands.
		h.do(func() {
			w.menuHolds = 1
			r1 := w.handle(wmSysCommand, scKeyMenu, 'F')
			r2 := w.handle(wmSysCommand, scKeyMenu, ' ')
			r3 := w.handle(wmSysCommand, scMouseMenu, 0)
			w.showSystemMenu(0, 0)
			if r1 != 0 || r2 != 0 || r3 != 0 || w.menuHolds != 1 || h.p.menuWindow != nil {
				t.Errorf("visible foreground menuHolds gap re-entered: r=(%d,%d,%d) holds=%d menuWindow=%v",
					r1, r2, r3, w.menuHolds, h.p.menuWindow)
			}
			w.menuHolds = 0
		})

		// Minimize w: menu bar triggers stay blocked while Alt+Space passes through to DefWindowProc.
		h.do(func() { w.Minimize() })
		h.waitFor("window minimized", func() bool { return call(procIsIconic, w.hwnd) != 0 }, h.threadState)
		h.activate(anchor)
		h.do(func() {
			call(procSetForegroundWindow, w.hwnd)
			r1 := w.handle(wmSysCommand, scKeyMenu, 'F')
			r2 := w.handle(wmSysCommand, scKeyMenu, 0)
			r3 := w.handle(wmSysCommand, scMouseMenu, 0)
			w.showSystemMenu(0, 0)
			if r1 != 0 || r2 != 0 || r3 != 0 || w.menuHolds != 0 || h.p.menuWindow != nil {
				t.Errorf("minimized menu bar triggered tracking: r=(%d,%d,%d) holds=%d menuWindow=%v",
					r1, r2, r3, w.menuHolds, h.p.menuWindow)
			}
		})
		h.do(func() { postMessage(w.hwnd, wmSysCommand, scKeyMenu, ' ') })
		defer func() {
			if h.menuMode() || h.threadWindow(classMenu, 0) != 0 {
				postMessage(w.hwnd, wmCancelMode, 0, 0)
			}
		}()
		h.waitWindow("minimized Alt+Space system menu", classMenu, 0)
		h.press(vkEscape)
		h.waitFor("minimized Alt+Space system menu closes", func() bool {
			return !h.menuMode() && h.threadWindow(classMenu, 0) == 0
		}, h.threadState)
	})
}

func TestGUIWebViewNewWindows(t *testing.T) {
	requireWebView2(t)
	server := webPage(`<title>Links</title><style>body {margin:0} a {display:block; padding:5px}</style>
		<a href="/gesture" target="_blank">New window</a>
		<script>
		setTimeout(() => { window.open("/automatic"); window.ambi.postMessage("attempted"); }, 0);
		</script>`)
	defer server.Close()
	runHarness(t, func(h *harness) {
		rec := &webViewRecorder{}
		w := webViewTestWindow(h, rec)
		h.activate(w)
		spec := webViewTestSpec("web")
		h.do(func() { w.SyncHosts([]platform.HostSpec{spec}) })
		webLoad(h, w, rec, spec.ID, server.URL+"/")
		h.waitFor("non-gesture popup attempt", func() bool {
			return rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool { return ev.Data == "attempted" })
		}, rec.dump)
		h.moveTo(h.screen(w, spec.Rect.X+25, spec.Rect.Y+12))
		h.click(platform.PointerButtonPrimary)
		h.waitFor("gesture popup event", func() bool {
			return rec.saw(platform.WebViewEventNewWindow, func(ev platform.WebViewEvent) bool { return ev.URL == server.URL+"/gesture" })
		}, rec.dump)
		h.do(func() {
			if rec.saw(platform.WebViewEventNewWindow, func(ev platform.WebViewEvent) bool { return ev.URL == server.URL+"/automatic" }) {
				t.Error("a non-gesture popup emitted an event")
			}
		})
	})
}
