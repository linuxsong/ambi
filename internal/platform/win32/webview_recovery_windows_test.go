//go:build windows

package win32

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWebViewTerminationDuringInitialization(t *testing.T) {
	for _, browserLost := range []bool{true, false} {
		p := &plat{}
		handler := &win32LifecycleSpyHandler{}
		w := &window{p: p, h: handler, webHosts: make(map[string]*webHost)}
		host := &webHost{w: w, spec: platform.HostSpec{ID: "wv"}}
		w.webHosts["wv"] = host
		const target = "https://example.com/first"
		if err := w.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: target}); err != nil {
			t.Fatal(err)
		}
		host.markTerminated(browserLost)
		if !host.session.isBrowserLost() || host.navigation.resumeURL() != target {
			t.Fatalf("early recovery unavailable: %+v", host.navigation)
		}
		drainWin32Posted(p)
		if len(host.commands) != 0 || host.navigation.resumeURL() != target || len(handler.hostEvents) != 1 ||
			handler.hostEvents[0].ev.Kind != platform.WebViewEventTerminated {
			t.Fatalf("after termination: nav=%+v events=%+v", host.navigation, handler.hostEvents)
		}
	}
}

func TestWebViewCanceledDialog(t *testing.T) {
	p := &plat{}
	handler := &win32LifecycleSpyHandler{}
	w := &window{p: p, h: handler, webHosts: make(map[string]*webHost)}
	host := &webHost{w: w, spec: platform.HostSpec{ID: "wv"}, dialogs: map[uint64]webDialog{1: {}, 2: {}}}
	w.webHosts["wv"] = host
	for _, id := range []uint64{1, 2} {
		host.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventDialog, ReqID: id})
	}
	delete(host.dialogs, 1)
	drainWin32Posted(p)
	if len(handler.hostEvents) != 1 || handler.hostEvents[0].ev.ReqID != 2 {
		t.Fatalf("delivered dialogs = %+v", handler.hostEvents)
	}
}
