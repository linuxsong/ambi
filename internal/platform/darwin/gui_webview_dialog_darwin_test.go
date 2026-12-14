//go:build darwin && !ios && arm64

package darwin

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// webFixture is a window with WebView hosts filling 300x200 points.
type webFixture struct {
	t       *testing.T
	w       *window
	handler *webTestHandler
	closed  bool
}

func newWebFixture(t *testing.T, title string, allow func(string) bool, ids ...string) *webFixture {
	t.Helper()
	f := &webFixture{t: t, handler: &webTestHandler{allow: allow}}
	onMain(t, func() {
		var err error
		f.w, err = newWindow(gui, platform.WindowOptions{Title: title, Width: 300, Height: 200, Hidden: true}, f.handler)
		if err != nil {
			panic(err)
		}
		f.w.SyncHosts(f.specs(ids...))
	})
	t.Cleanup(func() {
		if !f.closed {
			onMain(t, f.w.Close)
		}
	})
	return f
}

func (f *webFixture) specs(ids ...string) []platform.HostSpec {
	r := platform.Rect{W: 300, H: 200}
	var specs []platform.HostSpec
	for _, id := range ids {
		specs = append(specs, platform.HostSpec{ID: id, Kind: platform.HostWebView, Rect: r, Clip: r,
			Mode: platform.HostLive, Config: platform.WebViewConfig{Ephemeral: true}})
	}
	return specs
}

func (f *webFixture) command(id string, cmd platform.WebViewCommand) {
	f.t.Helper()
	onMain(f.t, func() {
		if err := f.w.HostCommand(id, cmd); err != nil {
			panic(err)
		}
	})
}

func (f *webFixture) mark() int {
	var n int
	onMain(f.t, func() { n = len(f.handler.events) })
	return n
}

// await waits for the first event after from that matches and returns it.
func (f *webFixture) await(from int, what string, match func(platform.WebViewEvent) bool) platform.WebViewEvent {
	f.t.Helper()
	var found platform.WebViewEvent
	waitFor(f.t, what, 10*time.Second, func() bool {
		var seen bool
		onMain(f.t, func() {
			for _, event := range f.handler.events[from:] {
				if !seen && match(event) {
					found, seen = event, true
				}
			}
		})
		return seen
	})
	return found
}

func (f *webFixture) navigate(id, address string) {
	f.t.Helper()
	from := f.mark()
	f.command(id, platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: address})
	f.await(from, "load "+address, func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventLoad && e.Err == nil && e.URL == address
	})
}

func webMessage(data string) func(platform.WebViewEvent) bool {
	return func(e platform.WebViewEvent) bool { return e.Kind == platform.WebViewEventMessage && e.Data == data }
}

func webEventKind(kind platform.WebViewEventKind) func(platform.WebViewEvent) bool {
	return func(e platform.WebViewEvent) bool { return e.Kind == kind }
}

func htmlServer(t *testing.T, pages map[string]string) *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, page)
	}))
	t.Cleanup(server.Close)
	return server
}

// TestGUIWebViewDialogs checks ADR-014 section 3.2 against WebKit: the
// values that each answer gives the page, the opener of a cross-origin
// iframe's dialog, the dialog cutout, and that snapshots and Agent captures
// fail instead of hanging while a dialog blocks the page.
func TestGUIWebViewDialogs(t *testing.T) {
	requireGUI(t)
	frames := htmlServer(t, map[string]string{"/frame": `<!doctype html><script>
window.addEventListener('message', () => setTimeout(() => { alert('from frame'); parent.postMessage('frame-done', '*') }));
parent.postMessage('frame-ready', '*');
</script>`})
	main := htmlServer(t, map[string]string{"/": `<!doctype html><title>dialogs</title><script>
window.addEventListener('message', e => window.ambi.postMessage(e.data));
function later(f) { setTimeout(() => window.ambi.postMessage(f())) }
</script><iframe src="` + frames.URL + `/frame"></iframe>`})
	page := main.URL + "/"
	f := newWebFixture(t, "WebView dialog test", func(raw string) bool {
		return strings.HasPrefix(raw, main.URL+"/") || strings.HasPrefix(raw, frames.URL+"/")
	}, "web")
	from := f.mark()
	f.navigate("web", page)
	f.await(from, "iframe load", webMessage("frame-ready"))

	open := func(js string, kind platform.WebViewDialogKind) platform.WebViewEvent {
		t.Helper()
		from := f.mark()
		f.command("web", platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: js, ReqID: 1})
		return f.await(from, fmt.Sprintf("dialog %d", kind), func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventDialog && e.Dialog == kind
		})
	}
	answer := func(d platform.WebViewEvent, ok bool, text, want string) {
		t.Helper()
		from := f.mark()
		reply := platform.WebViewCommand{Kind: platform.WebViewCmdReply, ReqID: d.ReqID, OK: ok, Text: text}
		f.command("web", reply)
		// A second answer to the same request is ignored.
		f.command("web", reply)
		f.await(from, "page result "+want, webMessage(want))
	}

	d := open(`later(() => { alert('hello'); return 'alert-done' })`, platform.WebViewDialogAlert)
	if d.Data != "hello" || !d.MainFrame || d.Origin != main.URL {
		t.Fatalf("main frame alert: %+v", d)
	}
	// The ui cuts the dialog card out of the live view.
	cut := platform.Rect{X: 50, Y: 40, W: 200, H: 120}
	onMain(t, func() {
		s := f.specs("web")
		s[0].Cutout, s[0].CutoutRadius = cut, 8
		f.w.SyncHosts(s)
		h := f.w.webHosts["web"]
		if h.mask == 0 || h.hole.Size.W != 200 || h.hole.Size.H != 120 || h.holeRadius != 8 || sendBool(h.container, "isHidden") {
			panic(fmt.Sprintf("dialog cutout: mask %v hole %+v radius %v", h.mask, h.hole, h.holeRadius))
		}
		if h.webInteractive() {
			panic("a host showing a dialog card accepts focus")
		}
	})
	answer(d, true, "", "alert-done")
	onMain(t, func() {
		f.w.SyncHosts(f.specs("web"))
		if h := f.w.webHosts["web"]; h.mask != 0 || len(h.requests) != 0 {
			panic("closing the dialog left its cutout or request")
		}
	})

	d = open(`later(() => 'confirm:' + confirm('sure?'))`, platform.WebViewDialogConfirm)
	if d.Data != "sure?" {
		t.Fatalf("confirm: %+v", d)
	}
	// A menu over the page needs a snapshot, and the Agent captures the
	// page; with the page blocked both must fail promptly.
	from = f.mark()
	captured := make(chan platform.HostImage, 1)
	onMain(t, func() {
		s := f.specs("web")
		s[0].Mode, s[0].Occlude = platform.HostSnapshot, s[0].Clip
		f.w.SyncHosts(s)
		f.w.CaptureHost("web", func(img platform.HostImage) { captured <- img })
	})
	f.await(from, "failed snapshot", webEventKind(platform.WebViewEventSnapshot))
	select {
	case img := <-captured:
		if img.Pixels != nil {
			t.Fatal("captured a page blocked by a dialog")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Agent capture hangs while a dialog is open")
	}
	onMain(t, func() {
		if f.w.HostSnapshot("web").Pixels != nil {
			panic("snapshot of a page blocked by a dialog")
		}
		f.w.SyncHosts(f.specs("web"))
	})
	answer(d, true, "", "confirm:true")
	answer(open(`later(() => 'confirm:' + confirm('again?'))`, platform.WebViewDialogConfirm), false, "", "confirm:false")

	d = open(`later(() => 'prompt:' + prompt('name?', 'default'))`, platform.WebViewDialogPrompt)
	if d.Data != "name?" || d.Default != "default" {
		t.Fatalf("prompt: %+v", d)
	}
	answer(d, true, "ambi", "prompt:ambi")
	answer(open(`later(() => 'prompt:' + prompt('name?'))`, platform.WebViewDialogPrompt), false, "ignored", "prompt:null")

	d = open(`frames[0].postMessage('alert', '*')`, platform.WebViewDialogAlert)
	if d.Data != "from frame" || d.MainFrame || d.Origin != frames.URL {
		t.Fatalf("iframe alert: %+v", d)
	}
	answer(d, true, "", "frame-done")
}

// TestGUIWebViewFileChooserAndNewWindows checks ADR-014 sections 3.3 and
// 3.4: a cancelled file chooser gives the page no files, and only user
// actions report new windows. Eval runs with a user gesture, like a click.
func TestGUIWebViewFileChooserAndNewWindows(t *testing.T) {
	requireGUI(t)
	server := htmlServer(t, map[string]string{
		"/": `<!doctype html><title>windows</title>
<input type="file" id="files" multiple><input type="file" id="folder" webkitdirectory>
<a id="blank" target="_blank" href="/popup-link">link</a>
<script>window.ambi.postMessage('automatic:' + (window.open('/popup-automatic') === null))</script>`,
		"/popup-link": "", "/popup-script": "", "/popup-automatic": "",
	})
	page := server.URL + "/"
	f := newWebFixture(t, "WebView window test", func(raw string) bool { return strings.HasPrefix(raw, server.URL+"/") }, "web")
	from := f.mark()
	f.navigate("web", page)
	f.await(from, "blocked automatic window.open", webMessage("automatic:true"))

	eval := func(js string) {
		f.command("web", platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: js, ReqID: 1})
	}
	opens := func(path string) {
		t.Helper()
		from := f.mark()
		if path == "/popup-link" {
			eval(`document.getElementById('blank').click()`)
		} else {
			eval(`window.open('` + path + `')`)
		}
		f.await(from, "new window "+path, func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventNewWindow && e.URL == server.URL+path
		})
	}
	opens("/popup-link")
	opens("/popup-script")

	chooser := func(id string, want func(platform.WebViewEvent) bool) {
		t.Helper()
		from := f.mark()
		eval(`document.getElementById('` + id + `').click()`)
		e := f.await(from, "file chooser "+id, webEventKind(platform.WebViewEventFileChooser))
		if !want(e) {
			t.Fatalf("file chooser %s: %+v", id, e)
		}
		f.command("web", platform.WebViewCommand{Kind: platform.WebViewCmdReply, ReqID: e.ReqID})
		from = f.mark()
		f.command("web", platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: `document.getElementById('` + id + `').files.length`, ReqID: 2})
		f.await(from, "files after cancel", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventEval && e.ReqID == 2 && e.Err == nil && e.Result == "0"
		})
	}
	chooser("files", func(e platform.WebViewEvent) bool { return e.Multiple && !e.Directories })
	chooser("folder", func(e platform.WebViewEvent) bool { return e.Directories })

	time.Sleep(300 * time.Millisecond)
	onMain(t, func() {
		if u := f.w.webHosts["web"].url(); u != page {
			panic("the page navigated to " + u)
		}
		if n := len(f.w.webHosts["web"].requests); n != 0 {
			panic(fmt.Sprintf("%d requests left", n))
		}
		var opened []string
		for _, e := range f.handler.events {
			if e.Kind == platform.WebViewEventNewWindow {
				opened = append(opened, e.URL)
			}
		}
		if len(opened) != 2 {
			panic(fmt.Sprintf("new window events: %q", opened))
		}
	})
}

// TestGUIWebViewDestroyWithOpenRequests destroys hosts while WebKit waits
// for a dialog and a file chooser. WebKit raises an exception if their
// completion handlers are released without being called.
func TestGUIWebViewDestroyWithOpenRequests(t *testing.T) {
	requireGUI(t)
	server := htmlServer(t, map[string]string{"/": `<!doctype html><input type="file" id="files">`})
	page := server.URL + "/"
	f := newWebFixture(t, "WebView destroy test", func(raw string) bool { return strings.HasPrefix(raw, server.URL+"/") }, "dialog", "files")
	f.navigate("dialog", page)
	f.navigate("files", page)

	from := f.mark()
	f.command("dialog", platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: `setTimeout(() => prompt('pending'))`, ReqID: 1})
	f.command("files", platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: `document.getElementById('files').click()`, ReqID: 1})
	f.await(from, "pending dialog", webEventKind(platform.WebViewEventDialog))
	f.await(from, "pending file chooser", webEventKind(platform.WebViewEventFileChooser))

	var files *webHost
	onMain(t, func() {
		files = f.w.webHosts["files"]
		f.w.SyncHosts(f.specs("files"))
	})
	onMain(t, func() {
		f.w.Close()
		f.closed = true
	})
	// Let WebKit release the handlers and the views.
	time.Sleep(time.Second)
	onMain(t, func() {
		if files.view != 0 || len(files.requests) != 0 {
			panic("closing the window left the host or its request")
		}
	})
}
