//go:build windows

package win32

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestGUIWebViewLocalFilePolicy(t *testing.T) {
	requireWebView2(t)
	root := t.TempDir()
	dir := filepath.Join(root, "page")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	html := filepath.Join(dir, "index.html")
	if err := os.WriteFile(html, []byte(`<title>Local file</title><script src="../asset.js"></script>`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "asset.js"),
		[]byte(`window.ambi.postMessage("local-script-loaded");`), 0o600); err != nil {
		t.Fatal(err)
	}
	address := (&url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(html)}).String()
	runHarness(t, func(h *harness) {
		rec := &webViewRecorder{}
		allowFile := false // accessed only on the UI thread
		handler := &webPolicyRecorder{webViewRecorder: rec, allow: func(raw string) bool {
			u, err := url.Parse(raw)
			return platform.DefaultWebNavigation(raw) || allowFile && err == nil && u.Scheme == "file"
		}}
		var w *window
		h.do(func() {
			win, err := h.p.NewWindow(platform.WindowOptions{Width: 460, Height: 320}, handler)
			if err != nil {
				t.Error(err)
				return
			}
			w = win.(*window)
		})
		if w == nil {
			return
		}
		spec := webViewTestSpec("file")
		h.do(func() {
			w.SyncHosts([]platform.HostSpec{spec})
			command := platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: address}
			if err := w.HostCommand(spec.ID, command); err == nil || err.Error() != "win32: WebView navigation denied" {
				t.Errorf("default policy did not reject file navigation: %v", err)
			}
			allowFile = true
		})
		webLoad(h, w, rec, spec.ID, address)
		h.waitFor("file page loads a script outside its directory", func() bool {
			return rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool {
				return ev.Data == "local-script-loaded" && ev.Origin == "null"
			})
		}, rec.dump)
	})
}
