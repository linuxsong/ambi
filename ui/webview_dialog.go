package ui

import (
	"log/slog"
	"math"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/platform"
)

// JavaScript dialogs, file choosers and new windows of WebViews (ADR-014).

// WebDialogKind is the kind of a JavaScript dialog.
type WebDialogKind uint8

const (
	WebDialogAlert WebDialogKind = iota + 1
	WebDialogConfirm
	WebDialogPrompt
)

// WebDialog is a JavaScript alert, confirm or prompt opened by a page. The
// page script waits until Accept or Cancel is called.
type WebDialog struct {
	Kind      WebDialogKind
	Message   string
	Default   string // prompt default text
	Origin    string // security origin of the frame that opened the dialog, as WebMessage.Origin
	MainFrame bool   // opened by the main frame, not an iframe

	w    *windowRuntime
	st   *hostState
	req  uint64
	done bool
	text string // built-in prompt input
}

// Accept answers the dialog: an alert closes, confirm returns true and
// prompt returns text. Call it on the UI thread; only the first Accept or
// Cancel counts, and neither has an effect after the dialog was cancelled
// by a navigation or the WebView went away.
func (d *WebDialog) Accept(text string) { d.answer(true, text) }

// Cancel answers the dialog: an alert closes, confirm returns false and
// prompt returns null. See Accept.
func (d *WebDialog) Cancel() { d.answer(false, "") }

func (d *WebDialog) answer(ok bool, text string) {
	d.answerWith(ok, text, nil)
}

func (d *WebDialog) answerWith(ok bool, text string, replySink *[]pendingHostReply) {
	if d == nil || d.done || d.w == nil {
		return
	}
	w := d.w
	w.verifyMutation()
	d.done = true
	if d.st.dialog == d {
		d.st.dialog = nil
	}
	if w.closed || w.hosts[d.st.id] != d.st {
		return
	}
	if !ok || d.Kind != WebDialogPrompt {
		text = ""
	}
	cmd := platform.WebViewCommand{Kind: platform.WebViewCmdReply, ReqID: d.req, OK: ok, Text: text}
	if replySink != nil {
		*replySink = append(*replySink, pendingHostReply{st: d.st, cmd: cmd})
		return
	}
	w.sendHostCommand(d.st.id, cmd)
}

// OnDialog handles the page's JavaScript dialogs (alert, confirm and
// prompt) instead of the built-in dialog. The handler may answer later:
// keep d and call Accept or Cancel; the page script waits until then.
// Navigating the WebView cancels an unanswered dialog.
//
// Without a handler the WebView shows its own dialog over the page, titled
// with the frame's origin. While the WebView is not visible (KeepAlive
// out of the view tree, scrolled out, window hidden) an alert closes at
// once and is shown when it becomes visible; confirm and prompt are
// cancelled.
func (e *WebViewElement) OnDialog(fn func(cx *Context, d *WebDialog)) *WebViewElement {
	e.onDialog = fn
	return e
}

// OnNewWindow is called when the page opens a link in a new window
// (target=_blank) or calls window.open in response to a user action.
// window.open without a user action is blocked. No window is created
// and the page gets no window.opener: open url in a new WebView, the
// system browser, or ignore it.
//
// Without a handler the WebView navigates to url itself if its
// AllowNavigation policy allows it.
func (e *WebViewElement) OnNewWindow(fn func(cx *Context, url string)) *WebViewElement {
	e.onNewWindow = fn
	return e
}

func (w *windowRuntime) webDialogEvent(st *hostState, ev platform.WebViewEvent) {
	// Like Chromium, a new request replaces an unanswered one.
	w.cancelWebDialog(st)
	w.cancelWebPopups(st)
	d := &WebDialog{
		Kind: WebDialogKind(ev.Dialog), Message: ev.Data, Default: ev.Default,
		Origin: ev.Origin, MainFrame: ev.MainFrame,
		w: w, st: st, req: ev.ReqID, text: ev.Default,
	}
	if d.Kind < WebDialogAlert || d.Kind > WebDialogPrompt {
		d.answer(false, "")
		return
	}
	st.dialog = d
	if st.onDialog != nil {
		st.onDialog(w.hostContext(st), d)
		w.afterHandler(st.owner, causeEvent, st.id)
		return
	}
	st.card, st.cardFocus = d, true
	if !w.webDialogVisible(st) {
		w.hideWebCard(st)
	}
	w.markDirty()
}

// cancelWebDialog cancels the host's unanswered dialog and closes the
// built-in one, before a navigation or a newer dialog.
func (w *windowRuntime) cancelWebDialog(st *hostState) {
	w.cancelWebDialogWith(st, nil)
}

func (w *windowRuntime) cancelWebDialogWith(st *hostState, replySink *[]pendingHostReply) {
	if st.dialog != nil {
		st.dialog.answerWith(false, "", replySink)
	}
	if st.card != nil {
		st.card = nil
		w.markDirty()
	}
}

// endWebDialog closes the host's dialog that the platform already
// cancelled (its content process ended).
func (w *windowRuntime) endWebDialog(st *hostState) {
	if d := st.dialog; d != nil {
		d.done = true
		st.dialog = nil
	}
	if st.card != nil {
		st.card = nil
		w.markDirty()
	}
}

// webDialogVisible reports whether the host can show its built-in dialog.
// A window covered by other windows or minimized still counts as visible.
func (w *windowRuntime) webDialogVisible(st *hostState) bool {
	return st.phase == hostActive && !st.lastSpec.Clip.Empty() && !w.hidden
}

// hideWebCard handles a built-in dialog that cannot be seen: an alert is
// answered and shown when the host is visible again; confirm and prompt
// are cancelled.
func (w *windowRuntime) hideWebCard(st *hostState) {
	w.hideWebCardWith(st, nil)
}

func (w *windowRuntime) hideWebCardWith(st *hostState, replySink *[]pendingHostReply) {
	d := st.card
	if d.Kind == WebDialogAlert {
		d.answerWith(true, "", replySink)
		st.cardFocus = true // when shown again
		return
	}
	d.answerWith(false, "", replySink)
	st.card = nil
}

func (w *windowRuntime) checkWebCardsWith(replySink *[]pendingHostReply) {
	for _, id := range w.hostOrder {
		st := w.hosts[id]
		if st == nil {
			continue
		}
		visible := w.webDialogVisible(st)
		if !visible && st.card != nil {
			w.hideWebCardWith(st, replySink)
		}
		if (st.optMenu != nil || st.ctxMenu != nil) &&
			(!visible || st.declDisabled || st.stopped || st.lastSpec.Disabled) {
			w.cancelWebPopupsWith(st, replySink)
		}
	}
}

// hasWebCards reports whether a built-in dialog is open or waits to be shown.
func (w *windowRuntime) hasWebCards() bool {
	for _, st := range w.hosts {
		if st.card != nil {
			return true
		}
	}
	return false
}

// closeWebCard closes the built-in dialog d of host id after the user
// answered it. Focus inside it returns to the WebView, as in a browser.
func (w *windowRuntime) closeWebCard(id string, d *WebDialog) {
	w.verifyMutation()
	st := w.hosts[id]
	if st == nil || st.card != d {
		return
	}
	st.card = nil
	if strings.HasPrefix(w.focus, id+"/") {
		w.setFocus(id, false)
	}
	w.markDirty()
}

const (
	webDialogWidth   = 400
	webDialogMaxText = 2000
	webDialogLines   = 24
)

// webDialogTitle follows Chromium: the origin without http(s) scheme, or
// a generic title for opaque and non-web origins. Subframes are named
// embedded pages (Chromium also names same-origin subframes like the
// main frame).
func webDialogTitle(origin string, mainFrame bool) string {
	return webDialogTitleWith(origin, mainFrame, &defaultStringsValue)
}

func webDialogTitleWith(origin string, mainFrame bool, str *Strings) string {
	var host string
	if u, err := url.Parse(origin); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		host = u.Host
	}
	return str.WebDialogTitle(host, mainFrame)
}

// webDialogMessage limits very long messages like Chromium; the text
// lines are limited when drawn.
func webDialogMessage(s string) string {
	if utf8.RuneCountInString(s) <= webDialogMaxText {
		return s
	}
	n := 0
	for i := range s {
		if n == webDialogMaxText {
			return s[:i] + "…"
		}
		n++
	}
	return s
}

func webDialogElement(id string, d *WebDialog, th *Theme, str *Strings, vis Rect) *DivElement {
	title := webDialogTitleWith(d.Origin, d.MainFrame, str)
	finish := func(cx *Cx, ok bool) {
		d.answer(ok, d.text)
		cx.w.closeWebCard(id, d)
	}
	cancelID := joinID(id, "dialog/cancel")
	card := Div().ID("dialog").Role(RoleDialog).Label(title).Column().Gap(12).Padding(16).
		Width(min(webDialogWidth, vis.Width)).MaxHeight(vis.Height).OverflowHidden().
		Background(th.Surface).Border(1, th.Border).Radius(th.RadiusLarge).Shadow(shadowMdPreset).
		TextColor(th.Text).TextRole(TextRoleBody).
		OnKeyDown(func(cx *Cx, e KeyEvent) bool {
			switch {
			case e.Key == KeyEscape && e.Mods == 0:
				finish(cx, false)
			case e.Key == KeyEnter && e.Mods == 0 && cx.w.focus != cancelID:
				finish(cx, true)
			default:
				return false
			}
			return true
		}).
		Child(Text(title).TextRole(TextRoleBodyStrong).MaxLines(2).Shrink(0))
	if msg := webDialogMessage(d.Message); msg != "" {
		card.Child(Div().Shrink(1).MinHeight(0).OverflowHidden().Child(Text(msg).MaxLines(webDialogLines)))
	}
	if d.Kind == WebDialogPrompt {
		card.Child(TextField("input", d.text).Label(title).
			OnChange(func(cx *Cx, v string) {
				d.text = v
				cx.w.markDirty()
			}).
			OnSubmit(func(cx *Cx) { finish(cx, true) }))
	}
	buttons := Div().Row().Gap(8).JustifyContent(End).Shrink(0)
	if d.Kind != WebDialogAlert {
		buttons.Child(Button("cancel", str.Cancel).OnClick(func(cx *Cx) { finish(cx, false) }))
	}
	buttons.Child(Button("ok", str.OK).Primary().OnClick(func(cx *Cx) { finish(cx, true) }))
	return card.Child(buttons)
}

// buildWebDialogs builds the built-in dialog of each WebView showing one
// (ADR-014 section 3.2), centered in the WebView's visible part. The card
// is the WebView node's only child, so it paints and hit-tests above the
// page and takes Tab focus in the WebView's place; the WebView itself
// takes no focus meanwhile. Run after the layers: they may contain WebViews.
func (b *builder) buildWebDialogs() error {
	w := b.w
	if w.hidden || len(b.f.hosts) == 0 {
		return nil
	}
	main := b.tree
	prevDyn := b.setDynamicLower(true)
	defer func() {
		b.tree = main
		b.setDynamicLower(prevDyn)
	}()
	for _, n := range b.f.hosts {
		st := w.webViewHost(n)
		if st == nil || st.card == nil || n.isHidden() || n.wv.stopped {
			continue
		}
		// The visible part, in n's space: the card centers on it. A WebView
		// and the nodes above it are built anew each frame (noViewReuse),
		// so the card's clip may include the viewports above n (ADR-096).
		g := b.f.window(n)
		vis := n.contentBox().Intersect(g.clip.translate(Point{-g.shift.X, -g.shift.Y}))
		if vis.Empty() {
			continue
		}
		if w.layerTree == nil {
			w.layerTree = layout.NewTree()
		}
		b.tree = w.layerTree
		if w.verifying() {
			b.tree.Reset()
		}
		prevTh, prevCtx, prevFixedTS := b.th, b.ctx, b.fixedTextScale
		b.th = b.f.effectiveTheme(n, prevTh)
		b.ctx = b.withStoredControlSize(b.f.effectiveControlSize(n))
		b.fixedTextScale = n.ts.fixedTextScale
		card := b.build(webDialogElement(n.id, st.card, b.th, b.appStrings(), vis), n, n.owner, n.id, n.ts, false)
		b.th, b.ctx, b.fixedTextScale = prevTh, prevCtx, prevFixedTS
		if len(b.errs) > 0 {
			return b.errs[0]
		}
		if card == nil {
			continue
		}
		avail := layout.Size[layout.AvailableSpace]{Width: layout.Definite(vis.Width), Height: layout.MaxContent()}
		if frameMetricsEnabled {
			w.metricCount(metricComputes, 1)
		}
		if err := b.computeLayout(card.lid, avail); err != nil {
			return err
		}
		l := b.tree.Layout(card.lid)
		// Whole device pixels keep the platform's hole on the card's edges.
		snap := func(v float32) float32 { return float32(math.Round(float64(v*b.scale))) / b.scale }
		x := snap(vis.X + (vis.Width-l.Size.Width)/2)
		y := snap(vis.Y + max(0, vis.Height-l.Size.Height)/2)
		b.place(card, Point{x - l.Location.X, y - l.Location.Y}, 1, vis)
		n.children = append(n.children, card)
		n.focusable = false
	}
	return nil
}

// webDialogCard returns the built-in dialog shown over WebView n, or nil.
func webDialogCard(n *node) *node {
	if n == nil || n.kind != kindWebView || len(n.children) == 0 {
		return nil
	}
	return n.children[0]
}

// webDialogOf returns the built-in dialog that n is part of, or that is
// shown over WebView n, in f.
func webDialogOf(f *frame, n *node) *node {
	for ; n != nil; n = f.parent(n) {
		if n.kind == kindWebView {
			return webDialogCard(n)
		}
	}
	return nil
}

// webDialogFocus is the element of card that takes focus: the prompt's
// input, otherwise OK.
func webDialogFocus(f *frame, card *node) *node {
	if n := f.byID.get(card.id + "/input"); n != nil {
		return n
	}
	return f.byID.get(card.id + "/ok")
}

// focusWebDialogs moves focus into newly shown built-in dialogs when the
// focus was on their WebView (and is no longer valid) or nowhere.
func (w *windowRuntime) focusWebDialogs(f *frame) {
	for _, n := range f.hosts {
		st := w.hosts[n.id]
		card := webDialogCard(n)
		if st == nil || !st.cardFocus || card == nil {
			continue
		}
		st.cardFocus = false
		if (w.focus != "" && w.focus != n.id) || f.blocked(card) {
			continue
		}
		if t := webDialogFocus(f, card); t != nil && w.setFocus(t.id, false) && t.kind == kindTextField {
			if ed := w.fieldEdit(t); ed != nil {
				ed.selectAll()
			}
		}
	}
}

func (w *windowRuntime) webFileChooser(id string, st *hostState, ev platform.WebViewEvent) {
	req := ev.ReqID
	var parent *Window
	if w.trayPanel == nil && !w.detached {
		parent = w.handle
	}
	w.app.OpenFiles(w.ctx, OpenFileOptions{Multiple: ev.Multiple, Directories: ev.Directories, Parent: parent}, func(files []FileHandle, err error) {
		var paths []string
		if err == nil {
			for _, f := range files {
				if p := f.Path(); p != "" {
					paths = append(paths, p)
				}
				_ = f.Close()
			}
		}
		// A destroyed host has cancelled the request already.
		if w.closed || w.hosts[id] != st {
			return
		}
		w.sendHostCommand(id, platform.WebViewCommand{
			Kind: platform.WebViewCmdReply, ReqID: req, OK: len(paths) > 0, Paths: paths,
		})
	})
}

func (w *windowRuntime) webNewWindow(id string, st *hostState, u string) {
	if st.onNewWindow != nil {
		st.onNewWindow(w.hostContext(st), u)
		w.afterHandler(st.owner, causeEvent, st.id)
		return
	}
	if !st.canNavigate(u) {
		slog.Debug("ui: WebView dropped a new window", "id", id, "url", u)
		return
	}
	(&WebViewHandle{w: w, id: id}).Navigate(u)
}
