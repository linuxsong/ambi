//go:build windows

package win32

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWebNewWindowAddress(t *testing.T) {
	rec := &win32LifecycleSpyHandler{}
	w := &window{p: &plat{}, h: rec}
	h := &webHost{w: w, spec: platform.HostSpec{ID: "web", Kind: platform.HostWebView}}
	w.webHosts = map[string]*webHost{h.spec.ID: h}
	const url = "https://example.org/path#section"
	h.emitNewWindow("")
	h.emitNewWindow("about:blank")
	h.emitNewWindow(url)
	drainWin32Posted(w.p)
	if len(rec.hostEvents) != 1 || rec.hostEvents[0].ev.Kind != platform.WebViewEventNewWindow || rec.hostEvents[0].ev.URL != url {
		t.Fatalf("new window events = %+v, want only %q", rec.hostEvents, url)
	}
}
