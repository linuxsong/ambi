//go:build windows

package win32

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWebViewNavigationFailureDelivery(t *testing.T) {
	const original = "https://example.com/a"
	cmd := platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "https://example.com/b"}
	for _, mode := range []string{"ready", "queued", "creation", "creation and command", "queued before creation failure", "replaced"} {
		t.Run(mode, func(t *testing.T) {
			rec := &webViewRecorder{}
			w := &window{p: &plat{}, h: rec}
			host := &webHost{w: w, spec: platform.HostSpec{ID: "wv"}}
			host.navigation.source = original
			w.webHosts = map[string]*webHost{"wv": host}
			send := func(want error) {
				t.Helper()
				if err := w.HostCommand("wv", cmd); !errors.Is(err, want) {
					t.Fatalf("command returned %v, want %v", err, want)
				}
			}
			createErr := errors.New("controller failed")
			var want error
			var url string
			switch mode {
			case "ready":
				host.session.phase = webPhaseReady
				send(errWebHostClosed) // A null core rejects the command synchronously.
			case "queued":
				send(nil)
				host.session.phase = webPhaseReady
				host.runQueuedCommands()
				want, url = errWebHostClosed, cmd.URL
			case "creation":
				host.fail(0, createErr)
				want = createErr
			case "creation and command":
				host.fail(0, createErr)
				send(createErr)
			case "queued before creation failure":
				send(nil)
				host.fail(0, createErr)
				send(createErr) // Do not cancel the first command's error.
				want, url = createErr, cmd.URL
			case "replaced":
				host.fail(0, createErr)
				w.webHosts["wv"] = &webHost{w: w, spec: host.spec}
			}
			w.p.runPosted()
			if got := host.navigation.resumeURL(); got != original {
				t.Errorf("resume URL = %q, want %q", got, original)
			}
			if want == nil {
				if len(rec.events) != 0 {
					t.Fatalf("unexpected events: %+v", rec.events)
				}
			} else if len(rec.events) != 1 || rec.events[0].Kind != platform.WebViewEventLoad ||
				rec.events[0].URL != url || !errors.Is(rec.events[0].Err, want) {
				t.Fatalf("events = %+v, want one Load(%q, %v)", rec.events, url, want)
			}
		})
	}
}
