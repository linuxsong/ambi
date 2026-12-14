//go:build windows

package win32

import (
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32IMEWebViewFocus(t *testing.T) {
	requireWebView2(t)
	server := webPage(`<input id="field"><script>
	addEventListener("input", e => window.ambi.postMessage(e.target.value));
	</script>`)
	defer server.Close()
	runHarness(t, func(h *harness) {
		rec := &webViewRecorder{}
		w := webViewTestWindow(h, rec)
		h.activate(w)
		h.useLayout(layoutUS)
		spec := webViewTestSpec("web")
		h.do(func() { w.SyncHosts([]platform.HostSpec{spec}) })
		webLoad(h, w, rec, spec.ID, server.URL+"/")

		h.do(func() { w.SetTextInput(imeField("custom")) })
		if !h.hasInputContext(w) {
			h.fatalf("custom field has no input context before transfer")
		}
		var mark int
		h.do(func() {
			// Seed the displayed composition without depending on the IME's
			// support for ImmSetCompositionStringW. MoveFocus triggers an
			// actual WM_KILLFOCUS without an Ambi pointer-down commit.
			sendMessage(w.hwnd, wmIMEStartComposition, 0, 0)
			w.setPreedit("未定", len("未定"))
			mark = len(rec.log)
			spec.Focus = true
			w.SyncHosts([]platform.HostSpec{spec})
		})
		h.waitFor("native WebView child gets focus", func() bool {
			focus := call(procWebGetFocus)
			host := w.webFocused
			return host != nil && focus != host.container && host.ownsFocus(focus) &&
				rec.saw(platform.WebViewEventFocusIn, nil)
		}, rec.dump, h.threadState)
		if h.hasInputContext(w) {
			t.Error("Ambi retained its input context with the WebView child focused")
		}
		h.do(func() {
			field := imeField("custom")
			field.CaretX += 20
			w.SetTextInput(field)
		})
		if h.hasInputContext(w) {
			t.Error("updating the custom field reattached its context while WebView held focus")
		}
		h.do(func() {
			var got []string
			for _, entry := range rec.log[mark:] {
				if strings.HasPrefix(entry, "preedit ") || isText(entry) {
					got = append(got, entry)
				}
			}
			if want := []string{`preedit "" 0`, `text "未定"`}; !slices.Equal(got, want) || w.composing() {
				t.Errorf("composition on transfer = %q, want %q and no active composition", got, want)
			}
		})

		if ev := webEvalEvent(h, w, rec, spec.ID, `document.querySelector("input").focus(); document.activeElement.id`, 1); ev.Err != nil || ev.Result != `"field"` {
			h.fatalf("focus the page input: %+v", ev)
		}
		h.typeUnicode("網")
		h.waitFor("page receives text with its own focus", func() bool {
			return rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool { return ev.Data == "網" })
		}, rec.dump, h.threadState)
		if h.hasInputContext(w) {
			t.Error("typing in WebView reattached the Ambi input context")
		}

		h.do(func() {
			spec.Focus = false
			w.SyncHosts([]platform.HostSpec{spec})
		})
		h.waitFor("focus returns to the existing custom field", func() bool {
			return call(procWebGetFocus) == w.hwnd && rec.saw(platform.WebViewEventFocusOut, nil)
		}, rec.dump, h.threadState)
		if !h.hasInputContext(w) {
			t.Error("input context was not restored to the custom field")
		}
		if got := h.pendingComposition(w); got != "" {
			t.Errorf("input context restored with leftover composition %q", got)
		}
	})
}

func TestWin32IMENativeMenu(t *testing.T) {
	runHarness(t, func(h *harness) {
		rec := &recorder{}
		w := h.open(platform.WindowOptions{Title: "IME and menu bar", Width: 320, Height: 200}, rec)
		h.activate(w)
		h.useLayout(layoutUS)
		h.do(func() {
			h.p.SetMenus([]platform.Menu{{Title: "File", Items: []platform.MenuItem{{ID: "open", Title: "Open"}}}}, nil)
			w.SetTextInput(imeField("custom"))
		})
		if !h.hasInputContext(w) {
			h.fatalf("custom field has no input context")
		}
		for _, item := range []struct {
			key  uint16
			name string
		}{{vkLMenu, "Alt"}, {vkF10, "F10"}} {
			h.do(func() {
				w.dropComposition()
				// Exercise unhandled native menu keys while Ambi displays preedit,
				// independent of whether the installed IME consumes those keys.
				sendMessage(w.hwnd, wmIMEStartComposition, 0, 0)
				w.setPreedit("未定", len("未定"))
			})
			h.press(item.key)
			h.waitFor(item.name+" enters the native menu during preedit", func() bool {
				return h.p.menuWindow == w && h.menuMode()
			}, h.threadState)
			h.do(func() { t.Logf("%s menu entered with preedit %q", item.name, w.ime.preedit) })
			h.press(vkEscape)
			h.waitFor(item.name+" exits the native menu", func() bool {
				return h.p.menuWindow == nil && !h.menuMode()
			}, h.threadState)
		}
	})
}
