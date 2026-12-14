//go:build darwin && !ios && arm64

package darwin

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type webTestHandler struct {
	recorder
	allow  func(string) bool
	events []platform.WebViewEvent // UI thread only
}

func (r *webTestHandler) HostAllowNavigation(_, address string) bool { return r.allow(address) }
func (r *webTestHandler) HostEvent(_ string, event any) {
	r.events = append(r.events, event.(platform.WebViewEvent))
}

func TestGUIWebViewNavigationAndBridge(t *testing.T) {
	requireGUI(t)
	page := filepath.Join(t.TempDir(), "bridge.html")
	err := os.WriteFile(page, []byte(`<!doctype html>
<title>WebView bridge</title>
<script>
window.addEventListener('message', e => window.ambi.postMessage(e.data));
window.ambi.onMessage = message => window.ambi.postMessage('echo:' + message);
</script>
<iframe sandbox="allow-scripts" srcdoc="<script>
	window.webkit.messageHandlers.ambi.postMessage('iframe');
	parent.postMessage('iframe-ran', '*');
</script>"></iframe>
<a id="denied" href="https://example.invalid/">Denied</a>
`), 0600)
	if err != nil {
		t.Fatal(err)
	}
	address := (&url.URL{Scheme: "file", Path: page}).String()
	var w *window
	denied := false
	handler := &webTestHandler{allow: func(raw string) bool {
		denied = denied || strings.HasPrefix(raw, "https://example.invalid/")
		return raw == address || raw == "about:srcdoc" || raw == "about:blank"
	}}
	command := func(cmd platform.WebViewCommand) {
		onMain(t, func() {
			if err := w.HostCommand("web", cmd); err != nil {
				panic(err)
			}
		})
	}
	await := func(what string, match func(platform.WebViewEvent) bool) {
		t.Helper()
		waitFor(t, what, 5*time.Second, func() bool {
			var seen bool
			onMain(t, func() {
				for _, event := range handler.events {
					seen = seen || match(event)
				}
			})
			return seen
		})
	}
	onMain(t, func() {
		var err error
		w, err = newWindow(gui, platform.WindowOptions{Title: "WebView bridge test", Hidden: true}, handler)
		if err != nil {
			panic(err)
		}
		r := platform.Rect{W: 300, H: 200}
		w.SyncHosts([]platform.HostSpec{{ID: "web", Kind: platform.HostWebView, Rect: r, Clip: r,
			Mode: platform.HostLive, Config: platform.WebViewConfig{Script: "window.injected = 41", Ephemeral: true}}})
	})
	t.Cleanup(func() { onMain(t, w.Close) })
	command(platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: address})
	await("local page load", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventLoad && e.Err == nil && e.URL == address
	})
	await("page title", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventTitle && e.Title == "WebView bridge"
	})
	await("iframe executed", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventMessage && e.Data == "iframe-ran" && e.Origin == "null"
	})
	command(platform.WebViewCommand{Kind: platform.WebViewCmdPostMessage, Data: "hello\n\"WebKit\""})
	await("round trip", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventMessage && e.Data == "echo:hello\n\"WebKit\"" && e.Origin == "null"
	})
	command(platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: "document.querySelector('#denied').click(); window.injected + 1", ReqID: 1})
	await("eval", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventEval && e.ReqID == 1 && e.Err == nil && e.Result == "42"
	})
	waitFor(t, "navigation denial", 5*time.Second, func() bool {
		var got bool
		onMain(t, func() { got = denied && w.webHosts["web"].url() == address })
		return got
	})
	onMain(t, func() {
		for _, event := range handler.events {
			if event.Kind == platform.WebViewEventMessage && event.Data == "iframe" {
				panic("a subframe message reached the application")
			}
		}
	})
}

func TestGUIWebViewNavigationPolicy(t *testing.T) {
	requireGUI(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, `<title>Original</title><a id="denied" href="/denied">Denied</a>`)
		case "/redirect-denied":
			http.Redirect(w, r, "/denied", http.StatusFound)
		case "/redirect-allowed":
			http.Redirect(w, r, "/allowed", http.StatusFound)
		case "/denied":
			fmt.Fprint(w, `<title>Denied</title><script>window.ambi.postMessage("denied script")</script>`)
		case "/allowed":
			fmt.Fprint(w, "<title>Allowed redirect</title>")
		}
	}))
	defer server.Close()

	var w *window
	denied := 0
	address := server.URL + "/"
	handler := &webTestHandler{allow: func(raw string) bool {
		if raw == server.URL+"/denied" {
			denied++
			return false
		}
		return strings.HasPrefix(raw, address)
	}}
	onMain(t, func() {
		var err error
		w, err = newWindow(gui, platform.WindowOptions{Title: "WebView navigation policy test", Hidden: true}, handler)
		if err != nil {
			panic(err)
		}
		r := platform.Rect{W: 300, H: 200}
		w.SyncHosts([]platform.HostSpec{{ID: "web", Kind: platform.HostWebView, Rect: r, Clip: r,
			Mode: platform.HostLive, Config: platform.WebViewConfig{Ephemeral: true}}})
	})
	t.Cleanup(func() { onMain(t, w.Close) })
	command := func(cmd platform.WebViewCommand) error {
		var err error
		onMain(t, func() { err = w.HostCommand("web", cmd) })
		return err
	}
	navigate := func(t *testing.T, path string) {
		t.Helper()
		if err := command(platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: server.URL + path}); err != nil {
			t.Fatal(err)
		}
	}
	await := func(t *testing.T, what string, match func(platform.WebViewEvent) bool) {
		t.Helper()
		waitFor(t, what, 5*time.Second, func() bool {
			var seen bool
			onMain(t, func() { seen = slices.ContainsFunc(handler.events, match) })
			return seen
		})
	}
	navigate(t, "/")
	await(t, "original load", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventLoad && e.URL == address && e.Err == nil
	})
	for i, tc := range []struct {
		name, path string
		want       []string
	}{
		{name: "denied link"},
		{name: "denied command", path: "/denied"},
		{name: "denied redirect", path: "/redirect-denied", want: []string{"start", "error"}},
		{name: "allowed redirect", path: "/redirect-allowed", want: []string{"start", "load"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var before int
			onMain(t, func() {
				handler.events = nil
				before = denied
			})
			req := uint64(i + 1)
			switch tc.path {
			case "":
				if err := command(platform.WebViewCommand{Kind: platform.WebViewCmdEval,
					JS: "document.querySelector('#denied').click()", ReqID: req + 10}); err != nil {
					t.Fatal(err)
				}
			case "/denied":
				if err := command(platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: server.URL + tc.path}); err == nil || err.Error() != "darwin: WebView navigation denied" {
					t.Fatalf("Navigate to a denied URL: %v", err)
				}
			default:
				navigate(t, tc.path)
			}
			if tc.path == "/redirect-allowed" {
				await(t, "allowed redirect completion", func(e platform.WebViewEvent) bool {
					return e.Kind == platform.WebViewEventLoad && e.URL == server.URL+"/allowed" && e.Err == nil
				})
			} else {
				waitFor(t, "navigation denial", 5*time.Second, func() bool {
					var seen bool
					onMain(t, func() { seen = denied > before })
					return seen
				})
				if tc.path == "/redirect-denied" {
					await(t, "denied redirect completion", func(e platform.WebViewEvent) bool {
						return e.Kind == platform.WebViewEventLoad && e.Err != nil
					})
				} else {
					// Allow any asynchronous cancellation callbacks to reach the event recorder.
					time.Sleep(300 * time.Millisecond)
				}
				if err := command(platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: "document.title", ReqID: req}); err != nil {
					t.Fatal(err)
				}
				await(t, "original title after denial", func(e platform.WebViewEvent) bool {
					return e.Kind == platform.WebViewEventEval && e.ReqID == req && e.Err == nil && e.Result == `"Original"`
				})
			}

			var events []platform.WebViewEvent
			onMain(t, func() { events = slices.Clone(handler.events) })
			var sequence []string
			for _, e := range events {
				switch e.Kind {
				case platform.WebViewEventLoadStart:
					sequence = append(sequence, "start")
				case platform.WebViewEventLoad:
					if e.Err != nil {
						sequence = append(sequence, "error")
					} else {
						sequence = append(sequence, "load")
					}
				case platform.WebViewEventMessage:
					if e.Data == "denied script" {
						t.Error("the denied page ran its script")
					}
				}
			}
			if !slices.Equal(sequence, tc.want) {
				t.Fatalf("load events = %v, want %v; all events: %+v", sequence, tc.want, events)
			}
			t.Logf("load events: %v", sequence)
		})
	}
}
