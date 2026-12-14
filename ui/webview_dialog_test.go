package ui

import (
	"reflect"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

const dialogHost = "root/wv"

func webDialogEvent(kind platform.WebViewDialogKind, req uint64) platform.WebViewEvent {
	return platform.WebViewEvent{
		Kind: platform.WebViewEventDialog, Dialog: kind, ReqID: req,
		Data: "Message", Origin: "https://example.com", MainFrame: true,
	}
}

func reply(req uint64, ok bool, text string) platform.WebViewCommand {
	return platform.WebViewCommand{Kind: platform.WebViewCmdReply, ReqID: req, OK: ok, Text: text}
}

// hostCommandsSince returns the host's commands after the first n.
func hostCommandsSince(h *Headless, n int) []platform.WebViewCommand {
	cmds := h.hostCommands(dialogHost)
	if n > len(cmds) {
		return nil
	}
	return cmds[n:]
}

func wantCommands(t *testing.T, got []platform.WebViewCommand, want ...platform.WebViewCommand) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %+v, want %+v", got, want)
	}
}

func openDialogHost(t *testing.T, v View) *Headless {
	t.Helper()
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	t.Cleanup(h.Close)
	return h
}

func TestWebViewBuiltinDialog(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Size(400).
			Child(Button("before", "Before")).
			Child(WebView("wv").Width(360).Height(240).URL("https://example.com"))
	})
	h := openDialogHost(t, v)
	h.Focus(dialogHost)
	base := len(h.hostCommands(dialogHost))

	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogConfirm, 1))
	noErrors(t, h)
	card := h.Find(dialogHost + "/dialog")
	if card == nil || card.Role != string(RoleDialog) || card.Label != "example.com says" {
		t.Fatalf("dialog = %+v, want a dialog titled example.com says", card)
	}
	if h.Focused() != dialogHost+"/dialog/ok" {
		t.Fatalf("focused = %q, want the dialog's OK", h.Focused())
	}
	spec, _ := h.hostSpec(dialogHost)
	cut := fromPlatformRect(spec.Cutout)
	if spec.Mode != platform.HostLive || spec.Focus || spec.CutoutRadius != LightTheme().RadiusLarge ||
		cut.Empty() || cut.Intersect(fromPlatformRect(spec.Clip)) != cut {
		t.Fatalf("spec = %+v, want Live, unfocused, with a cutout in the clip", spec)
	}

	// Tab stays in the dialog.
	for _, want := range []string{"cancel", "ok", "cancel"} {
		h.Press("tab")
		if h.Focused() != dialogHost+"/dialog/"+want {
			t.Fatalf("after tab focused = %q, want %s", h.Focused(), want)
		}
	}
	// Enter on Cancel activates Cancel; focus returns to the WebView.
	h.Press("enter")
	wantCommands(t, hostCommandsSince(h, base), reply(1, false, ""))
	if h.Find(dialogHost+"/dialog") != nil || h.Focused() != dialogHost {
		t.Fatalf("after answering: focused %q, dialog %v", h.Focused(), h.Find(dialogHost+"/dialog"))
	}
	if spec, _ := h.hostSpec(dialogHost); !spec.Cutout.Empty() || !spec.Focus {
		t.Fatalf("spec after answering = %+v, want focused without cutout", spec)
	}

	// Enter elsewhere accepts, Escape cancels; only the first answer counts.
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogConfirm, 2))
	h.Press("enter")
	h.Press("enter")
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogAlert, 3))
	if h.Find(dialogHost+"/dialog/cancel") != nil {
		t.Fatal("alert has a Cancel button")
	}
	h.Press("escape")
	wantCommands(t, hostCommandsSince(h, base+1), reply(2, true, ""), reply(3, false, ""))

	// Prompt: an embedded opaque origin, the default selected and replaced.
	ev := webDialogEvent(platform.WebViewDialogPrompt, 4)
	ev.Origin, ev.MainFrame, ev.Default = "null", false, "abc"
	h.emitHostEvent(dialogHost, ev)
	input := dialogHost + "/dialog/input"
	if text, caret, anchor := h.FieldText(input); h.Focused() != input || text != "abc" || min(caret, anchor) != 0 || max(caret, anchor) != 3 {
		t.Fatalf("prompt focus %q text %q caret %d anchor %d, want abc selected", h.Focused(), text, caret, anchor)
	}
	if card := h.Find(dialogHost + "/dialog"); card.Label != "An embedded page on this page says" {
		t.Fatalf("prompt title = %q", card.Label)
	}
	h.Type("xyz")
	h.Press("enter")
	wantCommands(t, hostCommandsSince(h, base+3), reply(4, true, "xyz"))

	// Focus elsewhere is not taken; a press on the page moves it in.
	h.Focus("root/before")
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogConfirm, 5))
	if h.Focused() != "root/before" {
		t.Fatalf("focused = %q, want root/before kept", h.Focused())
	}
	spec, _ = h.hostSpec(dialogHost)
	if spec.Cutout.Y-spec.Clip.Y < 4 {
		t.Fatalf("no page visible above the dialog: %+v", spec)
	}
	h.ClickAt(spec.Clip.X+2, spec.Clip.Y+2)
	if h.Focused() != dialogHost+"/dialog/ok" {
		t.Fatalf("after pressing the page focused = %q, want the dialog's OK", h.Focused())
	}
	if err := h.Click(dialogHost + "/dialog/ok"); err != nil {
		t.Fatal(err)
	}
	wantCommands(t, hostCommandsSince(h, base+4), reply(5, true, ""))
	noErrors(t, h)
}

func TestWebViewDialogHandlerAndNavigation(t *testing.T) {
	var got *WebDialog
	address := "https://example.com"
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Size(400).
			Child(Div().Row().Child(
				Button("go", "Go").OnClick(func(cx *Cx) { cx.WebView("wv").Navigate("https://example.com/next") }),
				Button("back", "Back").OnClick(func(cx *Cx) { cx.WebView("wv").Back() }),
				Button("reload", "Reload").OnClick(func(cx *Cx) { cx.WebView("wv").Reload() }),
				Button("close", "Close").OnClick(func(cx *Cx) { cx.WebView("wv").Close() }))).
			Child(WebView("wv").Size(200).URL(address).
				OnDialog(func(cx *Context, d *WebDialog) { got = d }))
	})
	h := openDialogHost(t, v)
	base := len(h.hostCommands(dialogHost))
	ev := webDialogEvent(platform.WebViewDialogConfirm, 1)
	ev.Data = "Sure?"

	h.emitHostEvent(dialogHost, ev)
	if got == nil || got.Kind != WebDialogConfirm || got.Message != "Sure?" || got.Origin != "https://example.com" || !got.MainFrame {
		t.Fatalf("handler got %+v", got)
	}
	if spec, _ := h.hostSpec(dialogHost); h.Find(dialogHost+"/dialog") != nil || !spec.Cutout.Empty() {
		t.Fatal("built-in dialog shown with a handler")
	}
	wantCommands(t, hostCommandsSince(h, base))
	d := got
	h.do(func() { d.Accept("ignored"); d.Cancel() })
	wantCommands(t, hostCommandsSince(h, base), reply(1, true, ""))

	// A newer dialog, a navigation and LoadStart cancel the unanswered one.
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogPrompt, 2))
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogPrompt, 3))
	if err := h.Click("root/go"); err != nil {
		t.Fatal(err)
	}
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogAlert, 4))
	h.emitHostEvent(dialogHost, platform.WebViewEvent{Kind: platform.WebViewEventLoadStart})
	wantCommands(t, hostCommandsSince(h, base+1),
		reply(2, false, ""), reply(3, false, ""),
		platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "https://example.com/next"},
		reply(4, false, ""))

	// The platform cancels on termination: no reply, and later answers are ignored.
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogPrompt, 5))
	d = got
	h.emitHostEvent(dialogHost, platform.WebViewEvent{Kind: platform.WebViewEventTerminated})
	h.do(func() { d.Accept("late") })
	wantCommands(t, hostCommandsSince(h, base+5), platform.WebViewCommand{Kind: platform.WebViewCmdReload})

	// Back, Reload and a declarative URL change cancel as well.
	base = len(h.hostCommands(dialogHost))
	for i, step := range []func(){
		func() { h.Click("root/back") },
		func() { h.Click("root/reload") },
		func() { update(h, v, func() { address = "https://example.com/declared" }); h.Settle() },
	} {
		h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogConfirm, uint64(10+i)))
		step()
	}
	wantCommands(t, hostCommandsSince(h, base),
		reply(10, false, ""), platform.WebViewCommand{Kind: platform.WebViewCmdBack},
		reply(11, false, ""), platform.WebViewCommand{Kind: platform.WebViewCmdReload},
		reply(12, false, ""), platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "https://example.com/declared"})

	// Close leaves the request to the platform; a later answer is ignored.
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogConfirm, 13))
	d = got
	h.Click("root/close")
	h.do(func() {
		d.Accept("")
		if !d.done || h.w.hosts[dialogHost] != nil {
			t.Errorf("after Close: answered %v, host %v", d.done, h.w.hosts[dialogHost])
		}
	})
	noErrors(t, h)
}

func TestWebViewDialogVisibility(t *testing.T) {
	show := true
	v := newView(func(cx *Cx) Element {
		d := Div().ID("root").Column().Size(400)
		if show {
			d.Child(WebView("wv").Size(200).KeepAlive().URL("https://example.com"))
		}
		return d
	})
	h := openDialogHost(t, v)
	base := len(h.hostCommands(dialogHost))
	shown := func() bool { return h.Find(dialogHost+"/dialog") != nil }

	// Not visible: an alert completes and waits; confirm is cancelled.
	show = false
	h.nextFrame()
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogAlert, 1))
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogAlert, 2))
	wantCommands(t, hostCommandsSince(h, base), reply(1, true, ""), reply(2, true, ""))
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogConfirm, 3))
	show = true
	h.nextFrame()
	if shown() {
		t.Fatal("cancelled confirm shown")
	}
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogAlert, 4))
	show = false
	h.nextFrame()
	show = true
	h.nextFrame()
	if !shown() {
		t.Fatal("alert answered while hidden is not shown again")
	}
	h.Press("enter")
	if shown() {
		t.Fatal("alert stays after OK")
	}
	wantCommands(t, hostCommandsSince(h, base+2), reply(3, false, ""), reply(4, true, ""))

	// Becoming invisible cancels a shown confirm; a hidden window counts.
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogConfirm, 5))
	h.do(func() { h.Window().Hide() })
	h.Settle()
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogAlert, 6))
	h.do(func() { h.Window().Activate() })
	h.Settle()
	if !shown() {
		t.Fatal("alert answered while the window was hidden is not shown")
	}
	wantCommands(t, hostCommandsSince(h, base+4), reply(5, false, ""), reply(6, true, ""))
	noErrors(t, h)
}

func TestWebViewDialogUnderOtherContent(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Size(400).
			Child(Button("toast", "Toast").OnClick(func(cx *Cx) { cx.Toast(Toast{Text: "Saved", Duration: -1}) })).
			Child(WebView("wv").Width(390).Height(260).URL("https://example.com"))
	})
	h := openDialogHost(t, v)
	h.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogConfirm, 1))
	if err := h.Click("root/toast"); err != nil {
		t.Fatal(err)
	}
	spec, _ := h.hostSpec(dialogHost)
	if spec.Mode != platform.HostSnapshot || !spec.Cutout.Empty() || spec.Focus {
		t.Fatalf("spec with a toast = %+v, want Snapshot without cutout", spec)
	}
	noErrors(t, h)
}

func TestWebViewNewWindowAndFileChooser(t *testing.T) {
	var opened []string
	handle, allow := false, true
	v := newView(func(cx *Cx) Element {
		wv := WebView("wv").Size(200).URL("https://example.com").
			AllowNavigation(func(string) bool { return allow })
		if handle {
			wv.OnNewWindow(func(cx *Context, u string) { opened = append(opened, u) })
		}
		return Div().ID("root").Child(wv)
	})
	h := openDialogHost(t, v)
	base := len(h.hostCommands(dialogHost))
	newWindow := func(u string) {
		h.emitHostEvent(dialogHost, platform.WebViewEvent{Kind: platform.WebViewEventNewWindow, URL: u})
	}

	newWindow("https://example.com/a")
	allow = false
	newWindow("https://example.com/b")
	allow, handle = true, true
	h.nextFrame()
	newWindow("https://example.com/c")
	if !reflect.DeepEqual(opened, []string{"https://example.com/c"}) {
		t.Fatalf("OnNewWindow got %v", opened)
	}
	h.emitHostEvent(dialogHost, platform.WebViewEvent{Kind: platform.WebViewEventFileChooser, ReqID: 9, Multiple: true})
	wantCommands(t, hostCommandsSince(h, base),
		platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "https://example.com/a"},
		platform.WebViewCommand{Kind: platform.WebViewCmdReply, ReqID: 9})
	noErrors(t, h)
}

func TestWebDialogTitleAndMessage(t *testing.T) {
	for _, c := range []struct {
		origin string
		main   bool
		want   string
	}{
		{"https://example.com", true, "example.com says"},
		{"http://localhost:8080", true, "localhost:8080 says"},
		{"https://ads.example", false, "An embedded page at ads.example says"},
		{"file://", true, "This page says"},
		{"null", true, "This page says"},
		{"null", false, "An embedded page on this page says"},
		{"", true, "This page says"},
	} {
		if got := webDialogTitle(c.origin, c.main); got != c.want {
			t.Errorf("webDialogTitle(%q, %v) = %q, want %q", c.origin, c.main, got, c.want)
		}
	}
	long := strings.Repeat("é", webDialogMaxText+5)
	if got := webDialogMessage(long); got != strings.Repeat("é", webDialogMaxText)+"…" {
		t.Errorf("long message kept %d runes", len([]rune(got)))
	}
}
