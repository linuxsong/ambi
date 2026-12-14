//go:build darwin && !ios && arm64

package darwin

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// TestGUIWebViewProcessTermination kills the WebContent process and checks
// ADR-014 section 3.5 against WebKit: no automatic reload, pending Eval ends
// with an error, and Reload recovers both a committed page and a navigation
// that had not committed when the process ended.
func TestGUIWebViewProcessTermination(t *testing.T) {
	requireGUI(t)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	var slowHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		title := "page"
		if r.URL.Path == "/slow" {
			title = "slow"
			if slowHits.Add(1) == 1 {
				<-release
			}
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, "<!doctype html><title>%s</title>", title)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(unblock) // runs first: Close waits for the blocked handler
	page, slow := server.URL+"/page", server.URL+"/slow"

	var w *window
	handler := &webTestHandler{allow: func(raw string) bool { return strings.HasPrefix(raw, server.URL+"/") }}
	command := func(cmd platform.WebViewCommand) {
		onMain(t, func() {
			if err := w.HostCommand("web", cmd); err != nil {
				panic(err)
			}
		})
	}
	mark := func() int {
		var n int
		onMain(t, func() { n = len(handler.events) })
		return n
	}
	await := func(from int, what string, match func(platform.WebViewEvent) bool) {
		t.Helper()
		waitFor(t, what, 10*time.Second, func() bool {
			var seen bool
			onMain(t, func() {
				for _, event := range handler.events[from:] {
					seen = seen || match(event)
				}
			})
			return seen
		})
	}
	kind := func(k platform.WebViewEventKind) func(platform.WebViewEvent) bool {
		return func(e platform.WebViewEvent) bool { return e.Kind == k }
	}
	loaded := func(address string) func(platform.WebViewEvent) bool {
		return func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventLoad && e.Err == nil && e.URL == address
		}
	}
	kill := func() int {
		t.Helper()
		var pid int
		onMain(t, func() {
			const method = "_webProcessIdentifier"
			if h := w.webHosts["web"]; sendBool(h.view, "respondsToSelector:", sel(method)) {
				pid = int(int32(send(h.view, method)))
			}
		})
		if pid <= 0 {
			t.Skip("WKWebView does not expose its WebContent process identifier")
		}
		from := mark()
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			t.Fatalf("kill WebContent process %d: %v", pid, err)
		}
		await(from, "process termination", kind(platform.WebViewEventTerminated))
		return from
	}

	onMain(t, func() {
		var err error
		w, err = newWindow(gui, platform.WindowOptions{Title: "WebView termination test", Hidden: true}, handler)
		if err != nil {
			panic(err)
		}
		r := platform.Rect{W: 300, H: 200}
		w.SyncHosts([]platform.HostSpec{{ID: "web", Kind: platform.HostWebView, Rect: r, Clip: r,
			Mode: platform.HostLive, Config: platform.WebViewConfig{Ephemeral: true}}})
	})
	t.Cleanup(func() { onMain(t, w.Close) })

	from := mark()
	command(platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: page})
	await(from, "page load", loaded(page))

	// A script that never returns keeps its Eval pending until the process ends.
	command(platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: "for (;;) {}", ReqID: 1})
	time.Sleep(200 * time.Millisecond)
	from = kill()
	await(from, "pending eval failure", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventEval && e.ReqID == 1 && e.Err != nil
	})
	onMain(t, func() { t.Logf("webView.URL after termination: %q", w.webHosts["web"].url()) })
	time.Sleep(time.Second)
	onMain(t, func() {
		for _, event := range handler.events[from:] {
			if event.Kind == platform.WebViewEventLoadStart {
				panic("WebKit reloaded the page by itself after the process ended")
			}
		}
	})

	from = mark()
	command(platform.WebViewCommand{Kind: platform.WebViewCmdReload})
	await(from, "reload after termination", loaded(page))
	command(platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: "document.title", ReqID: 2})
	await(from, "recovered page", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventEval && e.ReqID == 2 && e.Err == nil && e.Result == `"page"`
	})

	// End the process while a Navigate is still waiting for its response.
	from = mark()
	command(platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: slow})
	await(from, "slow load start", kind(platform.WebViewEventLoadStart))
	waitFor(t, "slow request", 10*time.Second, func() bool { return slowHits.Load() > 0 })
	kill()
	unblock()
	from = mark()
	command(platform.WebViewCommand{Kind: platform.WebViewCmdReload})
	await(from, "pending navigation after termination", loaded(slow))
}
