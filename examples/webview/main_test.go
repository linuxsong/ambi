package main

import (
	"path/filepath"
	"testing"

	"github.com/linuxsong/ambi/ui"
)

func TestLocalPageNavigation(t *testing.T) {
	for _, tc := range []struct{ path, address string }{
		{"/tmp/文件 #1.html", "file:///tmp/%E6%96%87%E4%BB%B6%20%231.html"},
		{"C:/Temp/a b.html", "file:///C:/Temp/a%20b.html"},
		{"//server/share/a.html", "file://server/share/a.html"},
	} {
		g := &gallery{address: pageURL(filepath.FromSlash(tc.path))}
		if !g.allowNavigation(tc.address) || g.allowNavigation(tc.address+".other") || g.allowNavigation("https://example.com/") {
			t.Errorf("navigation policy for %q (address %q)", tc.path, g.address)
		}
	}
}

func TestGalleryMessages(t *testing.T) {
	g := &gallery{address: pageURL("/tmp/offline.html")}
	w := ui.NewHeadless(g, ui.HeadlessOptions{Width: 660, Height: 520})
	defer w.Close()
	if n := w.Find(pageID); n == nil || n.ID != "webview/scroll/page" || n.Role != string(ui.RoleWebView) || n.Value != g.address {
		t.Fatalf("page = %+v", n)
	}
	if err := w.Click("webview/controls/send"); err != nil {
		t.Fatal(err)
	}
	if g.seq != 1 {
		t.Fatalf("sent %d messages", g.seq)
	}
	// Headless does not run JavaScript. Deliver the acknowledgement through
	// the page handler and notify its owner as a native WebView event would.
	receive := ui.NewActionOf[ui.WebMessage]("test.web_message", ui.Interact)
	w.Run(func(app *ui.App) {
		app.On(receive.Handle(func(cx *ui.Cx, msg ui.WebMessage) error {
			g.onMessage(cx, msg)
			cx.NotifyView(g)
			return nil
		}))
	})
	if err := w.Dispatch(receive.With(ui.WebMessage{Data: "Received Message 1 from Go", Origin: "file://"})); err != nil {
		t.Fatal(err)
	}
	if got := w.Find("webview/status").Label; got != "Page → Go: Received Message 1 from Go (file://)" {
		t.Fatalf("status = %q", got)
	}
	if err := w.Click("webview/controls/menu"); err != nil {
		t.Fatal(err)
	}
	if err := w.Click("webview/menu-panel/reload"); err != nil {
		t.Fatal(err)
	}
	if g.show != "" || len(w.Errors()) > 0 {
		t.Fatalf("after reload: show = %q, errors = %v", g.show, w.Errors())
	}
}
