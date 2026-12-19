package ui

import (
	"fmt"
	"image"
	"image/draw"
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// RoleWebView is the semantic role of WebView elements.
const RoleWebView Role = "webview"

// Context is an alias for Cx, the context passed to Render and event handlers.
type Context = Cx

// WebLoad describes the result of a WebView page load.
type WebLoad struct {
	URL string
	Err error
}

// WebMessage is a message sent from page scripts via window.ambi.postMessage.
// Origin is the sender frame's security origin (for example
// "https://example.com"). Messages from subframes (iframes) are dropped by
// the platform.
type WebMessage struct {
	Data   string
	Origin string
}

// WebViewElement embeds a native platform WebView hosted inside the window.
// Create it with WebView(id).
type WebViewElement struct {
	base
	url        string
	script     string
	ephemeral  bool
	keepAlive  bool
	allowNav   func(url string) bool
	onLoad     func(cx *Context, e WebLoad)
	onNavigate func(cx *Context, url string)
	onMessage  func(cx *Context, m WebMessage)
	onGone     func(cx *Context)

	onDialog    func(cx *Context, d *WebDialog)
	onNewWindow func(cx *Context, url string)
}

func (*WebViewElement) isElement() {}

// WebView returns a native WebView element with the given stable ID. The ID
// must be non-empty and unique among siblings.
func WebView(id string) *WebViewElement {
	return &WebViewElement{base: base{id: id, role: RoleWebView}}
}

// URL sets the declarative address of the WebView. Navigation is triggered
// only when this declarative value changes between renders; in-page
// navigation that changes the current page address does not snap back on
// subsequent renders while this value remains unchanged.
func (e *WebViewElement) URL(u string) *WebViewElement { e.url = u; return e }

// OnLoad is called when a page finishes loading or fails to load (including
// when the platform does not support WebView).
func (e *WebViewElement) OnLoad(fn func(cx *Context, ev WebLoad)) *WebViewElement {
	e.onLoad = fn
	return e
}

// OnNavigate is called when the WebView navigates to a new URL.
func (e *WebViewElement) OnNavigate(fn func(cx *Context, url string)) *WebViewElement {
	e.onNavigate = fn
	return e
}

// OnMessage is called when the main frame's page script sends a message via
// window.ambi.postMessage(data).
func (e *WebViewElement) OnMessage(fn func(cx *Context, m WebMessage)) *WebViewElement {
	e.onMessage = fn
	return e
}

// OnProcessGone is called when the page's web content process ends, for
// example after a crash or when the system reclaims memory. The WebView then
// shows a "WebView stopped" placeholder until the next page load starts;
// call cx.WebView(id).Reload() or Navigate to recover.
//
// Without a handler the WebView reloads the page once by itself, deferring
// the reload while a KeepAlive instance is out of the view tree. If the
// process ends again within 30 seconds of that reload, it shows the
// placeholder instead of reloading again.
func (e *WebViewElement) OnProcessGone(fn func(cx *Context)) *WebViewElement {
	e.onGone = fn
	return e
}

// KeepAlive retains the underlying native WebView instance in Hidden mode
// when the element disappears from the view tree, restoring it when the
// element reappears. Call cx.WebView(id).Close() to destroy a kept-alive
// instance explicitly.
func (e *WebViewElement) KeepAlive() *WebViewElement { e.keepAlive = true; return e }

// AllowNavigation sets the navigation policy function. When unset, only
// http:// and https:// URLs are allowed.
func (e *WebViewElement) AllowNavigation(fn func(url string) bool) *WebViewElement {
	e.allowNav = fn
	return e
}

// Script sets JavaScript injected at document start in the page content
// world. Changing Script destroys and recreates the native WebView instance.
func (e *WebViewElement) Script(js string) *WebViewElement { e.script = js; return e }

// Ephemeral gives each native WebView instance its own in-memory website
// data store instead of the shared persistent store. Its data is never
// written to disk and is discarded when the instance is destroyed. Like
// Script, this is a creation-time option: changing it recreates the instance.
func (e *WebViewElement) Ephemeral() *WebViewElement { e.ephemeral = true; return e }

// Label sets the accessibility and semantic label of the WebView. When unset,
// the current page title is used.
func (e *WebViewElement) Label(s string) *WebViewElement { e.label, e.hasLabel = s, true; return e }

// Disabled disables keyboard focus and interaction on the WebView.
func (e *WebViewElement) Disabled(d bool) *WebViewElement { e.disabled = d; return e }

// WebViewHandle performs imperative operations on a mounted WebView. Obtain
// one with cx.WebView(id).
type WebViewHandle struct {
	w  *windowRuntime
	id string
}

// WebView returns a handle for imperative operations on the WebView with the
// given ID. An exact ID takes precedence over the current scope, followed
// by a unique path suffix. An ambiguous suffix is reported to OnError and
// never targets a WebView. Operations are no-ops for missing hosts.
func (cx *Cx) WebView(id string) *WebViewHandle {
	full := cx.w.resolveHostID(cx, id)
	return &WebViewHandle{w: cx.w, id: full}
}

// Navigate navigates the WebView to url if allowed by its navigation policy.
func (h *WebViewHandle) Navigate(url string) {
	if h == nil || h.w == nil || h.w.closed || h.w.rechecking { // a Render run again (verify_notify.go) has no effects
		return
	}
	st := h.w.hosts[h.id]
	if st == nil {
		return
	}
	if !st.canNavigate(url) || h.w.closed || h.w.hosts[h.id] != st {
		return
	}
	h.navigate(st, platform.WebViewCommand{
		Kind: platform.WebViewCmdNavigate,
		URL:  url,
	})
}

// Back navigates back in the WebView's history.
func (h *WebViewHandle) Back() {
	if h == nil || h.w == nil || h.w.closed || h.w.rechecking { // a Render run again (verify_notify.go) has no effects
		return
	}
	st := h.w.hosts[h.id]
	if st == nil {
		return
	}
	h.navigate(st, platform.WebViewCommand{Kind: platform.WebViewCmdBack})
}

// Reload reloads the current page.
func (h *WebViewHandle) Reload() {
	if h == nil || h.w == nil || h.w.closed || h.w.rechecking { // a Render run again (verify_notify.go) has no effects
		return
	}
	st := h.w.hosts[h.id]
	if st == nil {
		return
	}
	h.navigate(st, platform.WebViewCommand{Kind: platform.WebViewCmdReload})
}

func (h *WebViewHandle) navigate(st *hostState, cmd platform.WebViewCommand) {
	w := h.w
	w.cancelWebDialog(st)
	if w.closed || w.hosts[h.id] != st {
		return
	}
	w.cancelWebPopups(st)
	if w.closed || w.hosts[h.id] != st {
		return
	}
	// A kept host can remount before the platform reports LoadStart.
	if err := w.sendWebNavigation(st, cmd); err == nil && !w.closed && w.hosts[h.id] == st {
		st.reloadPending = false
	}
}

// Eval evaluates js in the page content world and invokes cb on the UI thread
// with the JSON-encoded result or an error.
func (h *WebViewHandle) Eval(js string, cb func(result string, err error)) {
	if h == nil || h.w == nil || h.w.closed || h.w.rechecking { // a Render run again (verify_notify.go) has no effects
		return
	}
	st := h.w.hosts[h.id]
	if st == nil || h.w.isClosingOrClosed() || (h.w.ctx != nil && h.w.ctx.Err() != nil) {
		if cb != nil {
			cb("", platform.ErrUnsupported)
		}
		return
	}
	reqID := webEvalID.Add(1)
	if cb != nil {
		if st.evals == nil {
			st.evals = make(map[uint64]func(string, error))
		}
		st.evals[reqID] = cb
	}
	err := h.w.sendHostCommand(h.id, platform.WebViewCommand{
		Kind:  platform.WebViewCmdEval,
		JS:    js,
		ReqID: reqID,
	})
	if err != nil && st.evals[reqID] != nil {
		delete(st.evals, reqID)
		cb("", err)
	}
}

// PostMessage delivers msg to window.ambi.onMessage(msg) in the page content
// world if defined by the page.
func (h *WebViewHandle) PostMessage(msg string) {
	if h == nil || h.w == nil || h.w.closed || h.w.rechecking { // a Render run again (verify_notify.go) has no effects
		return
	}
	if h.w.hosts[h.id] == nil {
		return
	}
	h.w.sendHostCommand(h.id, platform.WebViewCommand{
		Kind: platform.WebViewCmdPostMessage,
		Data: msg,
	})
}

// Close destroys the native WebView instance (including kept-alive instances).
func (h *WebViewHandle) Close() {
	if h == nil || h.w == nil || h.w.closed || h.w.rechecking { // a Render run again (verify_notify.go) has no effects
		return
	}
	st := h.w.hosts[h.id]
	if st == nil {
		return
	}
	h.w.cancelWebPopups(st)
	if h.w.closed || h.w.hosts == nil || h.w.hosts[h.id] != st {
		return
	}
	delete(h.w.hosts, h.id)
	if h.w.presented != nil {
		h.w.presented.hostSpecs = h.w.liveHostSpecs(h.w.presented.hostSpecs)
	}
	h.w.clearHostInteraction(h.id)
	h.w.hostOrder = slices.DeleteFunc(h.w.hostOrder, func(s string) bool { return s == h.id })
	if h.w.closedHosts == nil {
		h.w.closedHosts = make(map[string]bool)
	}
	h.w.closedHosts[h.id] = true
	if h.w.plat != nil && h.w.lastTextInput.active && h.w.lastTextInput.id == h.id {
		h.w.lastTextInput = textInputSyncState{}
		h.w.plat.SetTextInput(nil)
		if h.w.closed {
			st.cancelEvals()
			return
		}
	}
	// Immediately sync without this host so the platform destroys it.
	filtered := make([]platform.HostSpec, 0, len(h.w.lastHosts))
	for _, s := range h.w.lastHosts {
		if s.ID != h.id {
			filtered = append(filtered, s)
		}
	}
	h.w.syncHosts(filtered)
	if !h.w.closed {
		h.w.markDirty()
	}
	st.cancelEvals()
}

// clearHostInteraction drops sessions owned by the outgoing instance.
// During commit, syncTextInput updates the platform after publication.
func (w *windowRuntime) clearHostInteraction(id string) {
	w.interact.clearHostSessionForID(id)
	if w.focus == id {
		w.clearComposition()
	}
}

// webViewNode holds per-frame WebView properties on a *node.
type webViewNode struct {
	url         string
	script      string
	ephemeral   bool
	keepAlive   bool
	allowNav    func(url string) bool
	onLoad      func(cx *Context, e WebLoad)
	onNavigate  func(cx *Context, url string)
	onMessage   func(cx *Context, m WebMessage)
	onGone      func(cx *Context)
	stopped     bool // the content process ended and no load has started since
	bindingFade bool // an opacity binding on the host or an ancestor is animating
	spec        platform.HostSpec
	// shift maps the host's space to spec's window coordinates: the shifts
	// of the plain scroll containers above it (frame.window).
	shift Point

	onDialog    func(cx *Context, d *WebDialog)
	onNewWindow func(cx *Context, url string)
}

func (wv *webViewNode) config() platform.WebViewConfig {
	return platform.WebViewConfig{Script: wv.script, Ephemeral: wv.ephemeral}
}

// webViewAutoReloadWindow bounds automatic recovery: a process that ends
// again this soon after an automatic reload stays stopped.
const webViewAutoReloadWindow = 30 * time.Second

type hostPhase uint8

const (
	hostActive  hostPhase = iota // present in the current frame
	hostMissing                  // absent for 1 frame: hidden first, destroyed next frame if still absent
	hostKept                     // absent with KeepAlive: hidden and retained
)

type hostState struct {
	id           string
	kind         platform.HostKind
	cfg          platform.WebViewConfig
	keepAlive    bool
	declDisabled bool
	phase        hostPhase
	lastSpec     platform.HostSpec

	declURL    string
	currentURL string
	title      string
	loadErr    error
	allowNav   func(url string) bool

	owner      View
	onLoad     func(cx *Context, e WebLoad)
	onNavigate func(cx *Context, url string)
	onMessage  func(cx *Context, m WebMessage)
	onGone     func(cx *Context)

	// Content process termination (ADR-014 section 3.5).
	stopped        bool      // show the placeholder until the next LoadStart
	reloadPending  bool      // reload when the host is next present
	lastAutoReload time.Time // last automatic reload, for the retry window

	// JavaScript dialogs and new windows (ADR-014 sections 3.1 to 3.4).
	onDialog    func(cx *Context, d *WebDialog)
	onNewWindow func(cx *Context, url string)
	dialog      *WebDialog // the unanswered dialog
	card        *WebDialog // the built-in dialog shown, possibly an answered alert
	cardFocus   bool       // focus the built-in dialog when it is first built

	evals map[uint64]func(result string, err error)

	snapImg    *ImageData
	snapOrig   platform.Image
	snapDirty  bool
	snapRegion platform.Rect

	// Composited host UI integration state (ADR-090).
	cursor    platform.Cursor
	hasCursor bool
	textInput platform.WebViewTextInput
	optMenu   *webOptionPopup
	ctxMenu   *webContextPopup

	// Headless fake host state:
	headlessCmds []platform.WebViewCommand
}

// A delayed native completion must never resolve a replacement's first Eval.
var webEvalID atomic.Uint64

func (st *hostState) cancelEvals() {
	pending := st.evals
	st.evals = nil
	for _, cb := range pending {
		cb("", platform.ErrCanceled)
	}
}

func defaultAllowNavigation(u string) bool {
	return platform.DefaultWebNavigation(u)
}

func (st *hostState) canNavigate(u string) bool {
	if st != nil && st.allowNav != nil {
		return st.allowNav(u)
	}
	return defaultAllowNavigation(u)
}

func (w *windowRuntime) supportsHost(kind platform.HostKind) bool {
	if w.hostUnsupported {
		return false
	}
	if w.plat == nil {
		return true // headless supports hosts by default unless hostUnsupported is set
	}
	if hs, ok := w.plat.(platform.HostSupport); ok {
		return hs.SupportsHost(kind)
	}
	return false
}

func (w *windowRuntime) hostIsComposited(kind platform.HostKind) bool {
	if !w.supportsHost(kind) || w.plat == nil {
		return false
	}
	if hc, ok := w.plat.(platform.HostCompositing); ok {
		return hc.HostIsComposited(kind)
	}
	return false
}

func (w *windowRuntime) compositedHostForwarder(n *node) platform.HostInputForwarder {
	if n == nil || n.kind != kindWebView || n.disabled || n.isHidden() || n.wv == nil || n.wv.stopped {
		return nil
	}
	if w.closedHosts[n.id] || w.hosts[n.id] == nil {
		return nil
	}
	if w.isModalBlocked() {
		return nil
	}
	if n.wv.spec.Mode != platform.HostLive || webDialogCard(n) != nil {
		return nil
	}
	if w.presented != nil && w.presented.blocked(n) {
		return nil
	}
	if !w.hostIsComposited(platform.HostWebView) {
		return nil
	}
	fwd, _ := w.plat.(platform.HostInputForwarder)
	return fwd
}

func hostLocalPoint(n *node, p Point) (float32, float32) {
	r := n.wv.spec.Rect
	return p.X - r.X, p.Y - r.Y
}

func (w *windowRuntime) leaveHostHover(mods platform.Modifiers) {
	id, st := w.takeHostHoverLeave()
	if id == "" || st == nil || w.hosts[id] != st || w.closedHosts[id] {
		return
	}
	if fwd, ok := w.plat.(platform.HostInputForwarder); ok {
		fwd.HostPointer(id, platform.PointerEvent{Kind: platform.PointerLeave, Mods: mods})
	}
}

func (w *windowRuntime) takeHostHoverLeave() (string, *hostState) {
	id, st := w.interact.host.hoverID, w.interact.host.hoverSt
	if id == "" {
		return "", nil
	}
	w.interact.host.hoverID = ""
	w.interact.host.hoverSt = nil
	if st == nil {
		st = w.hosts[id]
	}
	if st == nil || w.hosts[id] != st || w.closedHosts[id] || !w.hostIsComposited(platform.HostWebView) {
		return "", nil
	}
	return id, st
}

type pendingHostIME struct {
	id string
	st *hostState
	ev platform.HostIMEEvent
}

func (w *windowRuntime) endHostComposition(id string) {
	w.endHostCompositionTo(id, nil)
}

func (w *windowRuntime) endHostCompositionTo(id string, hostIMEs *[]pendingHostIME) {
	st := w.hosts[id]
	if id == "" || !w.composing || st == nil || w.closedHosts[id] || !w.hostIsComposited(platform.HostWebView) {
		return
	}
	ev := platform.HostIMEEvent{Kind: platform.HostIMEPreedit}
	if hostIMEs != nil {
		*hostIMEs = append(*hostIMEs, pendingHostIME{id: id, st: st, ev: ev})
		return
	}
	if w.deferHostIME() {
		w.stashHostIME(id, ev)
		return
	}
	if fwd, ok := w.plat.(platform.HostInputForwarder); ok {
		fwd.HostIME(id, ev)
	}
}

func (w *windowRuntime) resolveHostID(cx *Cx, id string) string {
	if _, ok := w.hosts[id]; ok {
		return id
	}
	if cx != nil {
		scoped := cx.ID(id)
		if _, ok := w.hosts[scoped]; ok {
			return scoped
		}
	}
	suffix := "/" + id
	var match string
	for k := range w.hosts {
		if strings.HasSuffix(k, suffix) {
			if match != "" {
				if cx != nil && !w.rechecking && !w.verifying() {
					err := fmt.Errorf("ui: ambiguous WebView ID suffix %q, use the full ID", id)
					if b := w.activeBuilder; b != nil {
						b.f.reportErrs = append(b.f.reportErrs, err)
					} else {
						w.reportOrEnqueueCommitError(err)
					}
				}
				return ""
			}
			match = k
		}
	}
	if match != "" {
		return match
	}
	if cx != nil {
		return cx.ID(id)
	}
	return id
}

func (b *builder) buildWebView(e *WebViewElement, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	if e.id == "" {
		b.errorf("WebView under %q needs a non-empty ID", scope)
		return nil
	}
	n := b.newNode(nodeBuild{kind: kindWebView, owner: owner, checked: -1}, parent)
	if !b.register(n, scope, e.id) || !b.attachRef(n, e.ref, scope) {
		return nil
	}
	b.setPrivate(n, e.private)
	b.f.private = true // WebView URL in Value requires CapSensitive
	n.scope = n.id
	n.disabled = disabled || e.disabled
	var fields stateFields
	if !n.disabled {
		if len(e.st.hover) != 0 {
			fields |= stateHover
			n.buildFlags |= nodeHoverFullFrame
		}
		if len(e.st.active) != 0 {
			fields |= stateHover | statePress
			n.buildFlags |= nodeHoverFullFrame | nodePressStyle
		}
	}
	if len(e.st.focus) != 0 {
		fields |= stateFocus
	}
	st := b.readState(n.id, fields)

	n.attrs = e.sem
	var s Style
	s.apply(&e.style)
	focused := b.w.focus == n.id
	var stateMask uint64
	refine := func(on bool, list []func(*Style)) {
		if !on {
			return
		}
		for _, fn := range list {
			if fn == nil {
				continue
			}
			r := verifyPureValue(b.w, "WebView state style:"+n.id, func() Style {
				var r Style
				fn(&r)
				return r
			})
			stateMask |= r.set[0] & paintBindingAllowed
			s.apply(&r)
		}
	}
	interactive := !n.disabled
	refine(interactive && st.hovered, e.st.hover)
	refine(focused, e.st.focus)
	refine(interactive && st.pressed && st.hovered, e.st.active)
	refine(n.disabled, e.st.disabled)
	n.hidden = s.hidden || (parent != nil && parent.hidden)
	if n.hasPaintBindings() {
		n.copyAttrsWithPaintStateMask(stateMask)
		b.slotOf(n)
	}
	if parent != nil && (parent.up == nil || parent.fillChild) && s.set[0]&sGrow == 0 && s.width.kind == lenAuto && s.height.kind == lenAuto {
		s.Grow(1)
	}
	n.ts = ts.inherit(&s, b.th)
	b.consumeToolbarNoShrink(&s)
	s.resolveEdges(n.ts.layoutDirection, ts.layoutDirection)
	var animOpacity float32 = -1
	var moving, effectMoving bool
	var wakeAt time.Time
	var target Style
	var hasTarget bool
	if n.hidden {
		b.resetStyleTransitions(st)
		b.prepareBuildStyle(n, &s, st, false)
	} else {
		animOpacity, moving, effectMoving, wakeAt, target, hasTarget = b.prepareBuildStyle(n, &s, st, true)
	}
	n.style = s
	if animOpacity >= 0 {
		n.fading, n.fade = true, animOpacity
	}
	if effectMoving {
		if b.f.movingEffects == nil {
			b.f.movingEffects = make(map[*node]bool)
		}
		b.f.movingEffects[n] = true
	}
	if hasTarget {
		if moving {
			b.moving = append(b.moving, n)
		} else {
			b.pendingColors = append(b.pendingColors, pendingColorNode{n: n, wakeAt: wakeAt})
		}
		if b.f.colorTargets == nil {
			b.f.colorTargets = make(map[*node]Style)
		}
		b.f.colorTargets[n] = target
	}
	b.trackMotion(n)

	n.role = RoleWebView
	n.focusable = !n.disabled
	n.wv = &webViewNode{
		url:        e.url,
		script:     e.script,
		ephemeral:  e.ephemeral,
		keepAlive:  e.keepAlive,
		allowNav:   e.allowNav,
		onLoad:     e.onLoad,
		onNavigate: e.onNavigate,
		onMessage:  e.onMessage,
		onGone:     e.onGone,

		onDialog:    e.onDialog,
		onNewWindow: e.onNewWindow,
	}
	hst := b.w.webViewHost(n)
	n.wv.stopped = hst != nil && hst.stopped
	n.hasLabel = e.hasLabel
	if e.hasLabel {
		n.label = e.label
	} else if hst != nil {
		n.label = hst.title
	}
	if hst != nil && hst.currentURL != "" {
		n.value = hst.currentURL
	} else if e.url != "" && b.w.plat == nil && !b.w.hostUnsupported {
		allow := defaultAllowNavigation
		if e.allowNav != nil {
			allow = e.allowNav
		}
		// The built-in headless host accepts navigation inline. Keep its initial
		// frame synchronous without predicting the result of a native command,
		// and avoid invoking application policy again during verification rebuilds.
		if verifyPureValue(b.w, "WebView URL policy:"+n.id, func() bool { return allow(e.url) }) {
			n.value = e.url
		}
	}
	b.f.hosts = append(b.f.hosts, n)
	n.lid = b.layoutNode(n, toLayoutStyle(&n.style, n.ts.layoutDirection), nil)
	return n
}

func toPlatformRect(r Rect) platform.Rect {
	return platform.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height}
}

func fromPlatformRect(r platform.Rect) Rect {
	return Rect{X: r.X, Y: r.Y, Width: r.W, Height: r.H}
}

// paintedNodeBounds returns the painted bounds of n in f, in window
// coordinates, after applying any active layout/enter offsets on n and its
// ancestors.
func paintedNodeBounds(f *frame, n *node) Rect {
	var path []*node
	for cur := n; cur != nil; cur = f.parent(cur) {
		path = append(path, cur)
	}
	var flip, offset Point
	for i := len(path) - 1; i >= 0; i-- {
		a := path[i]
		d := f.toParentSpace(a) // a layer root is in window coordinates
		offset.X += d.X
		offset.Y += d.Y
		if i > 0 {
			d := a.scrollShift()
			offset.X += d.X
			offset.Y += d.Y
		}
		if fx, ok := f.motionOf(a); ok {
			d := fx.shift
			if fx.flip {
				d.X += fx.layout.X - flip.X
				d.Y += fx.layout.Y - flip.Y
				flip = fx.layout
			}
			offset.X += d.X
			offset.Y += d.Y
		}
	}
	r := n.bounds
	r.X += offset.X
	r.Y += offset.Y
	if fx, _ := f.motionOf(n); fx.sized {
		r.Width, r.Height = fx.size.Width, fx.size.Height
	}
	return r
}

// computeHostSpecs is a pure function of f that computes the HostSpec (bounds,
// ancestor clipping, occlusion mode, stacking order and focus) for every host
// node in the frame according to ADR-007 section 2.5 and ADR-090 section 4.3.
func computeHostSpecs(f *frame, composited, modalBlocked bool) []platform.HostSpec {
	if f == nil || len(f.hosts) == 0 {
		return nil
	}
	specs := make([]platform.HostSpec, len(f.hosts))
	fillHostSpecs(f, composited, modalBlocked, 0, specs)
	return specs
}

func fillHostSpecs(f *frame, composited, modalBlocked bool, first int, specs []platform.HostSpec) {
	winRect := Rect{0, 0, f.width, f.height}

	// Precompute anchored layers on f.root.children for overlay hosts.
	type layerEntry struct {
		idx    int
		node   *node
		bounds Rect
	}
	var layers []layerEntry
	if !composited && f.root != nil {
		for i, c := range f.root.children {
			if c.layer != nil && !c.isHidden() {
				layers = append(layers, layerEntry{
					idx:    i,
					node:   c,
					bounds: paintedNodeBounds(f, c).Intersect(winRect),
				})
			}
		}
	}

	for i := range specs {
		order := first + i
		n := f.hosts[order]
		cfg := n.wv.config()
		// A stopped WebView is blank; hide it so the placeholder shows.
		if n.isHidden() || n.wv.stopped {
			g := f.window(n)
			spec := platform.HostSpec{
				ID:       n.id,
				Kind:     platform.HostWebView,
				Rect:     toPlatformRect(g.rect(n.bounds)),
				Clip:     platform.Rect{},
				Mode:     platform.HostHidden,
				Order:    order,
				Focus:    false,
				Disabled: modalBlocked,
				Config:   cfg,
			}
			n.wv.spec, n.wv.shift = spec, g.shift
			specs[i] = spec
			continue
		}

		// Walk from root to n to accumulate pure translation offsets,
		// ancestor clips, and detect non-translation animations.
		var path []*node
		for cur := n; cur != nil; cur = f.parent(cur) {
			path = append(path, cur)
		}
		var flip, offset, scrolled Point
		nonTranslate := n.wv.bindingFade
		vis := winRect
		for i := len(path) - 1; i >= 0; i-- {
			a := path[i]
			d := f.toParentSpace(a) // a layer root is in window coordinates
			offset.X, offset.Y = offset.X+d.X, offset.Y+d.Y
			scrolled.X, scrolled.Y = scrolled.X+d.X, scrolled.Y+d.Y
			// The style keeps the target for semantics. Paint uses the
			// current transition sample, including the first fade-in frame.
			zero := f.opacityZero(a)
			if a.fading {
				zero = a.fade <= 0
				nonTranslate = true
			}
			if zero || f.hostScaleZero(a) {
				vis = Rect{}
				break
			}
			if fx, ok := f.motionOf(a); ok {
				d := fx.shift
				if fx.flip {
					d.X += fx.layout.X - flip.X
					d.Y += fx.layout.Y - flip.Y
					flip = fx.layout
				}
				offset.X += d.X
				offset.Y += d.Y
				if fx.alpha < 1-colorEps || fx.lift || fx.scale != 0 {
					nonTranslate = true
				}
				if fx.sized && (math.Abs(float64(fx.size.Width-a.bounds.Width)) > layoutEps ||
					math.Abs(float64(fx.size.Height-a.bounds.Height)) > layoutEps) {
					nonTranslate = true
				}
			}
			if i > 0 && (a.style.overflowX != overflowVisible || a.style.overflowY != overflowVisible || a.scrollable) {
				cb := a.paddingBox()
				cb.X += offset.X
				cb.Y += offset.Y
				vis = vis.Intersect(cb)
			}
			if i > 0 {
				d := a.scrollShift()
				offset.X, offset.Y = offset.X+d.X, offset.Y+d.Y
				scrolled.X, scrolled.Y = scrolled.X+d.X, scrolled.Y+d.Y
			}
		}

		bounds := n.contentBox()
		bounds.X += offset.X
		bounds.Y += offset.Y
		if fx, _ := f.motionOf(n); fx.sized {
			bw := n.style.borderW
			bounds.Width = max(0, fx.size.Width-bw[3]-bw[1])
			bounds.Height = max(0, fx.size.Height-bw[0]-bw[2])
		}
		vis = bounds.Intersect(vis)

		if vis.Empty() {
			spec := platform.HostSpec{
				ID:       n.id,
				Kind:     platform.HostWebView,
				Rect:     toPlatformRect(bounds),
				Clip:     platform.Rect{},
				Mode:     platform.HostHidden,
				Order:    order,
				Focus:    false,
				Disabled: modalBlocked,
				Config:   cfg,
			}
			n.wv.spec, n.wv.shift = spec, scrolled
			specs[i] = spec
			continue
		}

		var occl, cut Rect
		var cutoutRadius float32
		mode := platform.HostLive
		hasDialog := webDialogCard(n) != nil
		if !composited {
			// occl accumulates the part of vis that something self-drawn covers
			// (HostSpec.Occlude): a platform snapshots only that part.
			cover := func(r Rect) {
				r = r.Intersect(vis)
				if r.Empty() {
					return
				}
				if occl.Empty() {
					occl = r
					return
				}
				x0, y0 := min(occl.X, r.X), min(occl.Y, r.Y)
				x1, y1 := max(occl.X+occl.Width, r.X+r.Width), max(occl.Y+occl.Height, r.Y+r.Height)
				occl = Rect{x0, y0, x1 - x0, y1 - y0}
			}
			if nonTranslate {
				cover(vis)
			}

			// 1. Modal occlusion: if a modal is open and the host is outside it.
			if f.modal != nil && !f.contains(f.modal, n) {
				cover(vis)
			}

			// 2. Anchored layer occlusion (menus, Select dropdowns, popovers,
			// completion lists, and PassThrough tooltips). If the host itself is
			// inside an anchored layer, only layers stacked after that layer can
			// occlude it.
			if len(layers) > 0 {
				hostLayerIdx := -1
				for _, le := range layers {
					if f.contains(le.node, n) {
						hostLayerIdx = le.idx
					}
				}
				for _, le := range layers {
					if le.idx <= hostLayerIdx {
						continue
					}
					cover(le.bounds)
				}
			}

			// 3. Toast occlusion.
			for _, t := range f.toasts {
				if !t.isHidden() {
					cover(paintedNodeBounds(f, t))
				}
			}

			// 4. Drag preview occlusion.
			cover(f.dragPreview)

			// 5. Built-in dialogs of WebViews stacked above this one.
			for _, m := range f.hosts[order+1:] {
				if c := webDialogCard(m); c != nil && !m.isHidden() {
					cover(paintedNodeBounds(f, c))
				}
			}

			// The built-in dialog of this WebView: a hole in the live view
			// (ADR-014 section 3.2.1). The platform cannot snapshot a page
			// showing a dialog, so with other occluders the snapshot fails and
			// the host is hidden until they go away.
			if c := webDialogCard(n); c != nil {
				cut = paintedNodeBounds(f, c).Intersect(vis)
				cutoutRadius = c.normalizedOuterRadii(&c.style)[0]
				if !occl.Empty() {
					cover(cut)
					cut = Rect{}
				}
			}
			if !occl.Empty() {
				mode = platform.HostSnapshot
			}
		}

		spec := platform.HostSpec{
			ID:       n.id,
			Kind:     platform.HostWebView,
			Rect:     toPlatformRect(bounds),
			Clip:     toPlatformRect(vis),
			Mode:     mode,
			Order:    order,
			Focus:    !modalBlocked && f.focus == n.id && !n.disabled && mode == platform.HostLive && cut.Empty() && !hasDialog && !f.blocked(n),
			Disabled: n.disabled || modalBlocked,
			Occlude:  toPlatformRect(occl),
			Config:   cfg,
		}
		if !cut.Empty() {
			spec.Cutout, spec.CutoutRadius = toPlatformRect(cut), cutoutRadius
		}
		n.wv.spec, n.wv.shift = spec, scrolled
		specs[i] = spec
	}
}

type pendingHostReply struct {
	st  *hostState
	cmd platform.WebViewCommand
}

type pendingHostNavigation struct {
	st     *hostState
	url    string
	reload bool
}

type pendingHostLeave struct {
	id string
	st *hostState
}

type hostCommitPlan struct {
	specs        []platform.HostSpec
	without      []platform.HostSpec
	hasRecreated bool
	releases     []hostReleasePlan
	leaves       []pendingHostLeave
	imes         []pendingHostIME
	oldReplies   []pendingHostReply
	otherReplies []pendingHostReply
	navigations  []pendingHostNavigation
	finishEvals  func()
}

func (p hostCommitPlan) hasWork() bool {
	return p.hasRecreated || len(p.specs) > 0 || len(p.releases) > 0 || len(p.leaves) > 0 ||
		len(p.imes) > 0 || len(p.oldReplies) > 0 || len(p.otherReplies) > 0 || len(p.navigations) > 0
}

func (w *windowRuntime) hostInstanceLive(id string, st *hostState) bool {
	return id != "" && st != nil && !w.closedHosts[id] && w.hosts[id] == st && w.hostIsComposited(platform.HostWebView)
}

// prepareHosts updates the window's host registry in pure memory during commit
// phase 1 and returns an outbound plan to execute after logical publication.
func (w *windowRuntime) prepareHostsInternal(f *frame) hostCommitPlan {
	if w.hosts == nil && len(f.hosts) == 0 {
		w.closedHosts = nil
		return hostCommitPlan{}
	}
	if w.hosts == nil {
		w.hosts = make(map[string]*hostState, len(f.hosts))
		// Window close, shutdown and headless teardown all cancel the window
		// context on the UI thread, sometimes after dropping w.hosts.
		cancel, hosts := w.cancel, w.hosts
		w.cancel = func() {
			cancel()
			for _, st := range hosts {
				st.cancelEvals()
			}
			clear(hosts)
		}
	}

	present := make(map[string]*node, len(f.hosts))
	var plan hostCommitPlan
	var recreated []string
	var retired []*hostState

	for _, n := range f.hosts {
		if w.closedHosts[n.id] {
			continue
		}
		present[n.id] = n
		wv := n.wv
		cfg, _ := wv.spec.Config.(platform.WebViewConfig)
		st := w.hosts[n.id]
		if st != nil && st.cfg != cfg {
			// Config changed: collect old-host cancellation replies bound to old st
			// before replacing it in w.hosts.
			w.cancelWebDialogWith(st, &plan.oldReplies)
			w.endWebPopups(st)
			if len(st.evals) != 0 {
				retired = append(retired, st)
			}
			w.clearHostInteraction(n.id)
			recreated = append(recreated, n.id)
			st = nil
		}
		if st == nil {
			st = &hostState{
				id:        n.id,
				kind:      platform.HostWebView,
				cfg:       cfg,
				keepAlive: wv.keepAlive,
				phase:     hostActive,
			}
			w.hosts[n.id] = st
			if !slices.Contains(w.hostOrder, n.id) {
				w.hostOrder = append(w.hostOrder, n.id)
			}
		}
		st.phase = hostActive
		st.keepAlive = wv.keepAlive
		st.declDisabled = n.disabled
		st.lastSpec = wv.spec
		st.allowNav = wv.allowNav
		st.owner = n.owner
		st.onLoad = wv.onLoad
		st.onNavigate = wv.onNavigate
		st.onMessage = wv.onMessage
		st.onGone = wv.onGone
		st.onDialog = wv.onDialog
		st.onNewWindow = wv.onNewWindow

		wantURL := ""
		if wv.url != st.declURL {
			st.declURL = wv.url
			wantURL = wv.url
		}
		wantReload := false
		if st.reloadPending {
			// The process ended while the host was absent; a declarative
			// navigation approved in the same frame replaces the reload.
			st.reloadPending = false
			wantReload = true
		}
		if wantURL != "" || wantReload {
			plan.navigations = append(plan.navigations, pendingHostNavigation{
				st:     st,
				url:    wantURL,
				reload: wantReload,
			})
		}
	}

	// Build the frame's complete HostSpec list: active hosts in their frame
	// order, followed by absent hosts in their first missing frame or with
	// KeepAlive.
	blocked := w.isModalBlocked()
	specs := make([]platform.HostSpec, 0, len(f.hostSpecs)+len(w.hostOrder))
	for _, s := range f.hostSpecs {
		if w.closedHosts[s.ID] {
			continue
		}
		n := present[s.ID]
		s.Order = len(specs)
		s.Disabled = (n != nil && n.disabled && s.Mode != platform.HostHidden) || blocked
		s.Focus = !blocked && w.focus == s.ID && f.webFocusEligible(n, s)
		if n != nil && n.wv != nil {
			n.wv.spec = s
		}
		if st := w.hosts[s.ID]; st != nil {
			st.lastSpec = s
			if n != nil && f.blocked(n) {
				w.cancelWebPopupsWith(st, &plan.otherReplies)
			}
		}
		specs = append(specs, s)
	}

	var keepOrder []string
	for _, id := range w.hostOrder {
		st := w.hosts[id]
		if st == nil {
			continue
		}
		if _, ok := present[id]; ok {
			keepOrder = append(keepOrder, id)
			continue
		}
		if st.keepAlive {
			st.phase = hostKept
			s := st.lastSpec
			s.Mode = platform.HostHidden
			s.Clip = platform.Rect{}
			s.Occlude = platform.Rect{}
			s.Cutout, s.CutoutRadius = platform.Rect{}, 0
			s.Focus = false
			s.Disabled = blocked
			s.Order = len(specs)
			st.lastSpec = s
			specs = append(specs, s)
			keepOrder = append(keepOrder, id)
			continue
		}
		if st.phase == hostActive {
			// First frame absent without KeepAlive: hide now, destroy on the
			// next frame if still absent.
			st.phase = hostMissing
			s := st.lastSpec
			s.Mode = platform.HostHidden
			s.Clip = platform.Rect{}
			s.Occlude = platform.Rect{}
			s.Cutout, s.CutoutRadius = platform.Rect{}, 0
			s.Focus = false
			s.Disabled = blocked
			s.Order = len(specs)
			st.lastSpec = s
			specs = append(specs, s)
			keepOrder = append(keepOrder, id)
			continue
		}
		// Absent for a second consecutive frame: destroy.
		if len(st.evals) != 0 {
			retired = append(retired, st)
		}
		delete(w.hosts, id)
	}
	w.hostOrder = keepOrder
	w.closedHosts = nil
	if len(recreated) > 0 {
		without := make([]platform.HostSpec, 0, len(w.lastHosts))
		for _, s := range w.lastHosts {
			if w.hosts[s.ID] != nil && !slices.Contains(recreated, s.ID) {
				without = append(without, s)
			}
		}
		plan.without = without
		plan.hasRecreated = true
	}
	w.checkWebCardsWith(&plan.otherReplies)

	if len(retired) != 0 {
		// Publish before calling user code. A reentrant close can interrupt
		// commit even before executeHostCommitPlan, so cover that gap too.
		cancel := w.cancel
		finish := func() {
			w.cancel = cancel
			for _, st := range retired {
				st.cancelEvals()
			}
		}
		plan.finishEvals = finish
		w.cancel = func() {
			cancel()
			finish()
		}
	}
	plan.specs = specs
	return plan
}

func (w *windowRuntime) liveHostSpecs(specs []platform.HostSpec) []platform.HostSpec {
	for i := range specs {
		if w.hosts[specs[i].ID] == nil {
			out := make([]platform.HostSpec, 0, len(specs)-1)
			for _, s := range specs {
				if w.hosts[s.ID] != nil {
					out = append(out, s)
				}
			}
			return out
		}
	}
	return specs
}

// executeHostCommitPlan runs outbound host operations strictly after logical
// publication (publishVersions), re-verifying !w.closed && w.hosts != nil and
// host identity after every reentrant platform/policy call.
// Order: releases -> leaves -> imes -> oldReplies -> syncHosts(without) ->
// syncHosts(specs) -> otherReplies -> policy checks / navigations / reloads.
func (w *windowRuntime) executeHostCommitPlan(f *frame, plan hostCommitPlan) {
	if plan.finishEvals != nil {
		defer plan.finishEvals()
	}
	if w.closed || w.hosts == nil {
		return
	}
	if !w.executeHostReleasesAndLeaves(plan.releases, plan.leaves) {
		return
	}
	if !w.executeHostIMEs(plan.imes) {
		return
	}
	// (a) Old-host pending cancel replies (still bound to the old *hostState) -> recreated syncHosts(without).
	if !w.executeHostReplies(plan.oldReplies, false) {
		return
	}
	if plan.hasRecreated {
		w.syncHosts(w.liveHostSpecs(plan.without))
		if w.closed || w.hosts == nil {
			return
		}
	}
	// (b) Create/update platform host instances for the committed frame.
	specs := w.liveHostSpecs(plan.specs)
	if len(specs) != len(plan.specs) && w.presented == f {
		w.presented.hostSpecs = specs
	}
	w.syncHosts(specs)
	if w.closed || w.hosts == nil {
		return
	}
	// (c) Non-recreated pending popup/dialog cancel replies.
	if !w.executeHostReplies(plan.otherReplies, true) {
		return
	}
	// (d) Policy checks and navigation/reload commands, per surviving host.
	w.executeHostNavigations(plan.navigations)
}

func (w *windowRuntime) executeHostReleasesAndLeaves(releases []hostReleasePlan, leaves []pendingHostLeave) bool {
	if len(releases) == 0 && len(leaves) == 0 {
		return !w.closed && w.hosts != nil
	}
	if w.plat == nil {
		return !w.closed && w.hosts != nil
	}
	fwd, ok := w.plat.(platform.HostInputForwarder)
	if !ok {
		return !w.closed && w.hosts != nil
	}
	if len(releases) > 0 {
		alive := func() bool { return !w.closed && w.hosts != nil }
		for _, rel := range releases {
			if !alive() {
				return false
			}
			if !w.hostInstanceLive(rel.id, rel.st) {
				continue
			}
			w.deliverHostReleasePlanWhile(rel, alive)
			if !alive() {
				return false
			}
		}
	}
	for _, lv := range leaves {
		if w.closed || w.hosts == nil {
			return false
		}
		if !w.hostInstanceLive(lv.id, lv.st) {
			continue
		}
		fwd.HostPointer(lv.id, platform.PointerEvent{Kind: platform.PointerLeave})
		if w.closed || w.hosts == nil {
			return false
		}
	}
	return true
}

func (w *windowRuntime) clearPendingHostIMEs() {
	if len(w.pendingHostIMEs) == 0 {
		return
	}
	clear(w.pendingHostIMEs)
	if cap(w.pendingHostIMEs) > postQueueShrinkCap {
		w.pendingHostIMEs = nil
	} else {
		w.pendingHostIMEs = w.pendingHostIMEs[:0]
	}
}

func (w *windowRuntime) flushPendingHostIMEs() {
	for len(w.pendingHostIMEs) > 0 {
		if w.closed || w.hosts == nil || w.plat == nil {
			w.clearPendingHostIMEs()
			return
		}
		imes := w.pendingHostIMEs
		w.pendingHostIMEs = nil
		ok := w.executeHostIMEs(imes)
		clear(imes)
		if !ok {
			w.clearPendingHostIMEs()
			return
		}
	}
}

func (w *windowRuntime) executeHostIMEs(imes []pendingHostIME) bool {
	if len(imes) == 0 || w.plat == nil {
		return !w.closed && w.hosts != nil
	}
	fwd, ok := w.plat.(platform.HostInputForwarder)
	if !ok {
		return !w.closed && w.hosts != nil
	}
	for _, ime := range imes {
		if w.closed || w.hosts == nil {
			return false
		}
		if !w.hostInstanceLive(ime.id, ime.st) {
			continue
		}
		fwd.HostIME(ime.id, ime.ev)
		if w.closed || w.hosts == nil {
			return false
		}
	}
	return true
}

func (w *windowRuntime) hostInLastHosts(st *hostState) bool {
	if st == nil {
		return false
	}
	for i := range w.lastHosts {
		if w.lastHosts[i].ID == st.id && w.lastHosts[i].Config == st.cfg {
			return true
		}
	}
	return false
}

func (w *windowRuntime) executeHostReplies(replies []pendingHostReply, requireLive bool) bool {
	for i := range replies {
		rep := &replies[i]
		if w.closed || w.hosts == nil {
			return false
		}
		if requireLive {
			if w.hosts[rep.st.id] != rep.st {
				continue
			}
			_ = w.sendHostCommand(rep.st.id, rep.cmd)
		} else {
			if w.closedHosts[rep.st.id] || !w.hostInLastHosts(rep.st) {
				continue
			}
			_ = w.sendHostStateCommand(rep.st, rep.cmd)
		}
		if w.closed || w.hosts == nil {
			return false
		}
	}
	return true
}

func (w *windowRuntime) executeHostNavigations(navs []pendingHostNavigation) {
	for _, nav := range navs {
		if !w.executeOneHostNavigation(nav) {
			return
		}
	}
}

func (w *windowRuntime) hostNavAlive(st *hostState) (ok, stop bool) {
	if w.closed || w.hosts == nil {
		return false, true
	}
	if w.hosts[st.id] != st {
		return false, false
	}
	return true, false
}

func (w *windowRuntime) executeOneHostNavigation(nav pendingHostNavigation) bool {
	ok, stop := w.hostNavAlive(nav.st)
	if !ok {
		return !stop
	}
	if nav.url != "" && nav.st.canNavigate(nav.url) {
		ok, stop = w.hostNavAlive(nav.st)
		if !ok {
			return !stop
		}
		if !w.clearHostOverlaysForNav(nav.st) {
			return !w.closed && w.hosts != nil
		}
		_ = w.sendWebNavigation(nav.st, platform.WebViewCommand{
			Kind: platform.WebViewCmdNavigate,
			URL:  nav.url,
		})
		return !w.closed && w.hosts != nil
	}
	if !nav.reload {
		return !w.closed && w.hosts != nil
	}
	ok, stop = w.hostNavAlive(nav.st)
	if !ok {
		return !stop
	}
	if !w.clearHostOverlaysForNav(nav.st) {
		return !w.closed && w.hosts != nil
	}
	w.autoReloadHost(nav.st)
	return !w.closed && w.hosts != nil
}

func (w *windowRuntime) clearHostOverlaysForNav(st *hostState) bool {
	w.cancelWebDialog(st)
	ok, _ := w.hostNavAlive(st)
	if !ok {
		return false
	}
	w.cancelWebPopups(st)
	ok, _ = w.hostNavAlive(st)
	return ok
}

func (f *frame) webFocusEligible(n *node, s platform.HostSpec) bool {
	return n != nil && n.wv != nil && !n.disabled && s.Mode == platform.HostLive &&
		s.Cutout.Empty() && webDialogCard(n) == nil && !f.blocked(n)
}

func (w *windowRuntime) nativeHostFocusDrifted(blocked bool) bool {
	f := w.presented
	for _, s := range w.lastHosts {
		want := !blocked && w.focus == s.ID && f != nil && f.webFocusEligible(f.byID.get(s.ID), s)
		if s.Focus != want {
			return true
		}
	}
	return false
}

func (w *windowRuntime) dispatchNativeMenu(isMacHost bool, fn func()) {
	if isMacHost {
		w.dispatchMacMenu(fn)
		return
	}
	native, ok := w.plat.(platform.NativeMenuBarWindow)
	if !ok || !native.HasNativeMenuBar() || w.closed {
		fn()
		return
	}
	sync := func() {
		if blocked := w.isModalBlocked(); !w.closed && w.nativeHostFocusDrifted(blocked) {
			w.syncHostsForModalState(blocked, false)
		}
	}
	sync()
	fn()
	sync()
}

// syncHostsForModalState immediately pushes updated Disabled/Focus fields to
// all active native hosts when w enters or leaves a cross-window modal block,
// without mutating any presented frame slice shared with the render thread.
// When force is true, SyncHosts is sent to the platform even if specs match
// w.lastHosts (e.g. when a blocked native WebView unexpectedly gained focus).
func (w *windowRuntime) syncHostsForModalState(blocked, force bool) {
	if len(w.lastHosts) == 0 {
		return
	}
	specs := slices.Clone(w.lastHosts)
	f := w.presented
	for i := range specs {
		s := &specs[i]
		if blocked {
			s.Disabled = true
			s.Focus = false
		} else {
			var n *node
			if f != nil {
				n = f.byID.get(s.ID)
			}
			if n != nil && n.wv != nil {
				s.Disabled = n.disabled && s.Mode != platform.HostHidden
				s.Focus = w.focus == s.ID && f.webFocusEligible(n, *s)
			} else if st := w.hosts[s.ID]; st != nil {
				s.Disabled = st.declDisabled && s.Mode != platform.HostHidden
				s.Focus = false
			} else {
				s.Disabled = false
				s.Focus = false
			}
		}
		if st := w.hosts[s.ID]; st != nil {
			st.lastSpec = *s
		}
	}
	// Cancel any in-flight HostFrameSync completions first so an older render
	// receipt cannot overwrite the updated Disabled/Focus state.
	w.invalidateHostFrames()
	w.syncHostsImpl(specs, force)
}

func (w *windowRuntime) compositedHostsHidden() bool {
	return (w.hidden || w.platHidden || w.winState.value == WindowStateMinimized || w.occluded()) &&
		w.hostIsComposited(platform.HostWebView)
}

// A visibility change may have no layout frame. Reuse the latest host
// geometry so restoring the window also restores its live hosts.
func (w *windowRuntime) syncHostVisibility() {
	if !w.closed && len(w.lastHosts) != 0 && w.lastHosts[0].WindowHidden != w.compositedHostsHidden() {
		w.syncHosts(w.lastHosts)
	}
}

// syncHosts sends specs to the platform only when the list differs from the
// previous frame.
func (w *windowRuntime) syncHosts(specs []platform.HostSpec) {
	w.syncHostsImpl(specs, false)
}

func (w *windowRuntime) syncHostsImpl(specs []platform.HostSpec, force bool) {
	if len(specs) != 0 {
		hidden := w.compositedHostsHidden()
		for i, spec := range specs {
			if spec.WindowHidden != hidden {
				specs = slices.Clone(specs)
				for j := i; j < len(specs); j++ {
					specs[j].WindowHidden = hidden
				}
				break
			}
		}
	}
	if w.plat == nil {
		w.hostSpecHistory = append(w.hostSpecHistory, slices.Clone(specs))
	}
	if force || !slices.Equal(specs, w.lastHosts) {
		// A logical commit can publish new geometry without submitting a GPU
		// frame. Supersede captured host specs before SyncHosts can reenter.
		w.hostSyncEpoch++
		if len(specs) == 0 {
			w.clearHostFrames()
		}
		w.lastHosts = slices.Clone(specs)
		w.syncCalls++
		if w.plat != nil {
			callsBefore := w.syncCalls
			w.plat.SyncHosts(specs)
			for reconcile := 0; !w.closed && w.plat != nil && w.syncCalls != callsBefore && reconcile < 8; reconcile++ {
				latest := w.liveHostSpecs(w.lastHosts)
				if len(latest) == 0 {
					w.clearHostFrames()
				}
				w.lastHosts = slices.Clone(latest)
				w.syncCalls++
				callsBefore = w.syncCalls
				w.plat.SyncHosts(latest)
			}
		} else if !w.supportsHost(platform.HostWebView) {
			if w.failedHosts == nil {
				w.failedHosts = make(map[string]bool)
			}
			seen := make(map[string]bool, len(specs))
			for _, s := range specs {
				seen[s.ID] = true
				if !w.failedHosts[s.ID] {
					w.failedHosts[s.ID] = true
					w.hostEvent(s.ID, platform.WebViewEvent{
						Kind: platform.WebViewEventLoad,
						Err:  platform.ErrUnsupported,
					})
				}
			}
			for id := range w.failedHosts {
				if !seen[id] {
					delete(w.failedHosts, id)
				}
			}
		}
	}
}

func (w *windowRuntime) sendWebNavigation(st *hostState, cmd platform.WebViewCommand) error {
	if w.closed || w.hosts[st.id] != st {
		return platform.ErrCanceled
	}
	err := w.sendHostStateCommand(st, cmd)
	if w.closed || w.hosts[st.id] != st {
		return err
	}
	if err != nil {
		// Missing hosts already report their creation failure through SyncHosts.
		if err != platform.ErrUnsupported || st.currentURL != "" && w.supportsHost(platform.HostWebView) {
			w.hostEvent(st.id, platform.WebViewEvent{Kind: platform.WebViewEventLoad, URL: cmd.URL, Err: err})
		}
		return err
	}
	// A native host can queue a command and reject it later. Only Navigate
	// and successful Load events confirm its URL. Headless accepts inline.
	if w.plat == nil && cmd.Kind == platform.WebViewCmdNavigate && st.currentURL != cmd.URL {
		st.currentURL = cmd.URL
		if n := w.presented.byID.get(st.id); n != nil && n.value != cmd.URL {
			w.markDirty()
		}
	}
	return nil
}

func (w *windowRuntime) sendHostCommand(id string, cmd platform.WebViewCommand) error {
	return w.sendHostStateCommand(w.hosts[id], cmd)
}

func (w *windowRuntime) sendHostStateCommand(st *hostState, cmd platform.WebViewCommand) error {
	if st != nil && w.plat == nil {
		st.headlessCmds = append(st.headlessCmds, cmd)
	}
	if !w.supportsHost(platform.HostWebView) {
		return platform.ErrUnsupported
	}
	if w.plat != nil && st != nil {
		return w.plat.HostCommand(st.id, cmd)
	}
	return nil
}

// A frame is built and painted before SyncHosts replaces old instances.
func (w *windowRuntime) webViewHost(n *node) *hostState {
	st := w.hosts[n.id]
	if st == nil || w.closedHosts[n.id] || st.cfg != n.wv.config() {
		return nil
	}
	return st
}

func (w *windowRuntime) hostSnapshot(st *hostState) *ImageData {
	if w.plat == nil {
		return st.snapImg
	}
	snap := w.plat.HostSnapshot(st.id)
	img := snap.Pixels
	if img == nil {
		if st.snapImg != nil {
			st.snapImg.rgba, st.snapOrig = nil, nil
		}
		return nil
	}
	// The platform may reuse one pixel buffer for successive snapshots.
	// The snapshot/frame event invalidates the cached texture even in that case.
	if st.snapOrig == img && st.snapImg != nil && !st.snapDirty && st.snapRegion == snap.Region {
		return st.snapImg
	}
	st.snapOrig, st.snapDirty, st.snapRegion = img, false, snap.Region
	if !w.hostIsComposited(platform.HostWebView) {
		img = copyHostPixels(img)
	}
	if st.snapImg == nil {
		st.snapImg = NewImage(img)
	} else {
		st.snapImg.Update(img)
	}
	return st.snapImg
}

// The platform can recycle a buffer after a replacement snapshot presents,
// but exit ghosts and asynchronous screenshots can still draw the old frame.
func copyHostPixels(img image.Image) *image.RGBA {
	bounds := img.Bounds()
	pixels := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(pixels, pixels.Rect, img, bounds.Min, draw.Src)
	return pixels
}

func (w *windowRuntime) hostEvent(id string, raw any) {
	if w.closed {
		return
	}
	ev, ok := raw.(platform.WebViewEvent)
	if !ok {
		return
	}
	st := w.hosts[id]
	if st == nil {
		return
	}
	switch ev.Kind {
	case platform.WebViewEventSnapshot:
		st.snapDirty = true
		w.markDirty()
	case platform.WebViewEventFrame:
		st.snapDirty = true
		if st.phase == hostActive && st.lastSpec.Mode != platform.HostHidden {
			w.markDirty()
		}
	case platform.WebViewEventCursor:
		if st.cursor != ev.Cursor || !st.hasCursor {
			st.cursor, st.hasCursor = ev.Cursor, true
			if w.plat != nil && w.presented != nil && w.interact.pointerIn && w.interact.scroll.id == "" && !w.isModalBlocked() {
				hit := w.presented.hitTest(w.interact.pointerPos)
				if hc := w.interact.host.captureID; hc != "" {
					if cn := w.presented.byID.get(hc); cn != nil && w.compositedHostForwarder(cn) != nil {
						hit = cn
					}
				}
				w.updateCursor(w.presented, hit)
			}
		}
	case platform.WebViewEventTextInput:
		if !ev.TextInput.Active && w.focus == id {
			w.clearComposition()
		}
		if st.textInput != ev.TextInput {
			st.textInput = ev.TextInput
			if w.plat != nil && w.presented != nil {
				w.syncTextInput(w.presented)
			}
		}
	case platform.WebViewEventOptionMenu:
		w.webOptionMenuEvent(st, ev)
	case platform.WebViewEventContextMenu:
		w.webContextMenuEvent(st, ev)
	case platform.WebViewEventLoadStart:
		w.cancelWebDialog(st)
		w.cancelWebPopups(st)
		if st.loadErr != nil || st.stopped {
			st.loadErr, st.stopped = nil, false
			w.markDirty()
		}
		st.reloadPending = false
	case platform.WebViewEventTerminated:
		w.hostTerminated(st)
	case platform.WebViewEventDialog:
		w.webDialogEvent(st, ev)
	case platform.WebViewEventFileChooser:
		w.webFileChooser(id, st, ev)
	case platform.WebViewEventNewWindow:
		w.webNewWindow(id, st, ev.URL)
	case platform.WebViewEventLoad:
		st.loadErr = ev.Err
		if ev.Err == nil && ev.URL != "" {
			st.currentURL = ev.URL
		}
		if st.onLoad != nil {
			load := WebLoad{URL: ev.URL, Err: ev.Err}
			if w.commitPhaseKind() == phaseInternal {
				w.postCommit = append(w.postCommit, postCommitEvent{
					kind:      postCommitWebViewLoad,
					id:        st.id,
					owner:     st.owner,
					webLoad:   load,
					onWebLoad: st.onLoad,
				})
			} else {
				st.onLoad(w.hostContext(st), load)
				w.afterHandler(st.owner, causeEvent, st.id)
			}
		}
		w.markDirty()
	case platform.WebViewEventNavigate:
		if !st.canNavigate(ev.URL) {
			return
		}
		st.currentURL = ev.URL
		if st.onNavigate != nil {
			st.onNavigate(w.hostContext(st), ev.URL)
			w.afterHandler(st.owner, causeEvent, st.id)
		}
		w.markDirty()
	case platform.WebViewEventTitle:
		if st.title != ev.Title {
			st.title = ev.Title
			w.markDirty()
		}
	case platform.WebViewEventMessage:
		if st.onMessage != nil {
			st.onMessage(w.hostContext(st), WebMessage{
				Data:   ev.Data,
				Origin: ev.Origin,
			})
			w.afterHandler(st.owner, causeEvent, st.id)
		}
	case platform.WebViewEventFocusIn:
		if w.isModalBlocked() {
			w.syncHostsForModalState(true, true)
			return
		}
		if n := w.presented.byID.get(id); n == nil || n.wv == nil || !w.presented.webFocusEligible(n, n.wv.spec) {
			return
		}
		if w.focus != id {
			w.leavePreedit(id)
			w.setFocus(id, false)
		}
	case platform.WebViewEventFocusOut:
		if w.focus == id {
			if ev.Delta == 0 {
				w.setFocus("", false)
			} else {
				w.moveFocus(ev.Delta)
				// The platform already relinquished focus. A traversal back
				// to the same instance leaves the published spec unchanged.
				if f := w.presented; !w.closed && f != nil && w.focus == id && w.hosts[id] == st &&
					!st.stopped && !w.isModalBlocked() && f.webFocusEligible(f.byID.get(id), st.lastSpec) {
					w.syncHostsForModalState(false, true)
				}
			}
		}
	case platform.WebViewEventEval:
		if st.evals != nil {
			cb := st.evals[ev.ReqID]
			delete(st.evals, ev.ReqID)
			if cb != nil {
				cb(ev.Result, ev.Err)
				w.afterHandler(st.owner, causeEvent, st.id)
			}
		}
	}
}

func (w *windowRuntime) hostTerminated(st *hostState) {
	if !w.isClosingOrClosed() && w.hosts[st.id] == st && w.focus == st.id {
		w.clearComposition()
	}
	w.endWebDialog(st)
	w.endWebPopups(st)
	st.cancelEvals()
	if w.isClosingOrClosed() || w.hosts[st.id] != st {
		return
	}
	st.reloadPending = false
	if st.onGone != nil {
		st.stopped = true
		st.onGone(w.hostContext(st))
		w.afterHandler(st.owner, causeEvent, st.id)
		w.markDirty()
		return
	}
	now := w.app.now()
	if !st.lastAutoReload.IsZero() && now.Sub(st.lastAutoReload) < webViewAutoReloadWindow {
		st.stopped = true
		w.markDirty()
		return
	}
	if st.phase != hostActive {
		st.reloadPending = true
		return
	}
	w.autoReloadHost(st)
}

func (w *windowRuntime) autoReloadHost(st *hostState) {
	st.lastAutoReload = w.app.now()
	err := w.sendHostStateCommand(st, platform.WebViewCommand{Kind: platform.WebViewCmdReload})
	if err != nil && !w.closed && w.hosts[st.id] == st {
		st.stopped = true
		w.markDirty()
	}
}

// Host geometry is computed before paint bindings are sampled. By the time
// we paint the host, all opacity bindings along its path have been evaluated.
func (b *builder) hostBindingFade(n *node) bool {
	for a := n; a != nil; a = b.f.parent(a) {
		pb := a.paintBindings()
		if pb == nil {
			continue
		}
		if a.id != "" && a.style.transition > 0 {
			if anim := b.stagedAnim(b.readState(a.id, 0)); anim != nil && b.now.Before(anim.opacity.end) {
				return true
			}
		}
		if src, ok := pb.opacity.(*Animated[float32]); ok && b.f.paintStateMask(a)&sOpacity == 0 {
			if _, moving, _, pending := src.sampleState(b.now); moving || pending {
				return true
			}
		}
	}
	return false
}

func (b *builder) paintWebView(sc *scene.Scene, n *node, opacity float32) {
	box := n.contentBox()
	if box.Empty() {
		return
	}
	if f := b.f; f != nil && !b.uncull {
		fade := b.hostBindingFade(n) && !b.w.hostIsComposited(platform.HostWebView)
		if f.repainted {
			// Repaints share the published host nodes and never sync specs.
			if fade != n.wv.bindingFade {
				b.paintNeedsRebuild, b.paintRebuildReason = true, fallbackStyle
				return
			}
		} else if fade || (n.wv.spec.Mode == platform.HostHidden && f.hasHostVisibilityOverrides()) {
			// A positive binding can also override a static zero. Refresh
			// this host before choosing the image and screenshot slot.
			n.wv.bindingFade = fade
			i := n.wv.spec.Order
			fillHostSpecs(f, b.w.hostIsComposited(platform.HostWebView), b.w.isModalBlocked(), i, f.hostSpecs[i:i+1])
		}
	}
	outer := n.normalizedOuterRadii(&n.style)
	bw := n.style.borderW[0] * n.zoom
	var innerR, radii [4]float32
	for i, r := range outer {
		innerR[i] = max(0, r-bw)
		radii[i] = innerR[i] * b.scale
	}
	concentricClip := outer != ([4]float32{}) && (!radiiFitBox(innerR, box) || box != n.paddingBox())
	if !uniformEdges(n.style.borderW) || concentricClip {
		b.clipInsideBorder(sc, n, box)
		defer sc.PopClip()
		radii = [4]float32{}
	}
	shot := b.markWebShot(sc, n, opacity)
	supported := b.w.supportsHost(platform.HostWebView)
	mode := n.wv.spec.Mode
	host := b.w.webViewHost(n)
	if host != nil && supported && (mode == platform.HostSnapshot || (b.w.plat != nil && mode == platform.HostLive)) {
		type paintSnapshot struct {
			pixels       *image.RGBA
			key, version uint64
			region       platform.Rect
		}
		// Snapshot lookup updates the host's cached region. Replay its
		// complete paint input, not the oracle's pre-lookup host state.
		snap := verifyPureValue(b.w, "host snapshot:"+n.id, func() paintSnapshot {
			img := b.w.hostSnapshot(host)
			if img == nil {
				return paintSnapshot{}
			}
			return paintSnapshot{pixels: img.rgba, key: img.key, version: img.version, region: host.snapRegion}
		})
		if snap.pixels != nil {
			dst := box
			if !snap.region.Empty() {
				r := snap.region
				dst = Rect{X: box.X + r.X, Y: box.Y + r.Y, Width: r.W, Height: r.H}
				if dst != box {
					radii = [4]float32{}
				}
			}
			index := len(sc.Images)
			sc.AddImage(scene.Image{
				Bounds:      b.phys(dst),
				Src:         snap.pixels,
				Key:         snap.key,
				Version:     snap.version,
				Radii:       radii,
				Opacity:     opacity,
				Host:        true,
				HostPrivate: b.redacting,
			})
			if shot != nil && shot.capture && mode == platform.HostLive && len(sc.Images) > index {
				shot.transition = index
			}
			return
		}
	}
	if supported && mode == platform.HostLive {
		if host == nil || host.loadErr == nil {
			return
		}
	}
	// Draw placeholder when the platform does not support WebView or when no
	// snapshot is available yet.
	sc.AddQuad(scene.Quad{
		Bounds:      b.phys(box),
		Fill:        toSceneColor(b.th.Surface, opacity),
		BorderColor: toSceneColor(b.th.Border, opacity),
		BorderWidth: b.scale,
		Radii:       radii,
	})
	str := b.appStrings()
	msg := str.WebViewSnapshot
	if !supported {
		msg = str.WebViewUnsupported
	} else if n.wv.stopped {
		msg = str.WebViewStopped
	} else if host != nil && host.loadErr != nil {
		msg = str.WebViewUnavailable
	}
	var appLang langID
	if b.w != nil && b.w.app != nil {
		appLang = b.w.app.lang
	}
	capSize, capWeight, capLH, _ := resolveTextRole(TextRoleCaption, b.th)
	st, opt := b.textOptions(textStyle{
		color:          b.th.TextMuted,
		size:           capSize,
		weight:         capWeight,
		lineHeight:     capLH,
		family:         n.ts.family,
		lang:           appLang,
		fixedTextScale: n.ts.fixedTextScale,
	}, max(0, box.Width-16))
	p := b.fonts.Layout(msg, st, opt)
	if p != nil && len(p.Lines) > 0 {
		sc.PushClip(b.phys(box))
		tx := (box.X + max(8, (box.Width-p.Width/b.scale)/2)) * b.scale
		ty := (box.Y + max(4, (box.Height-p.Height/b.scale)/2)) * b.scale
		col := toSceneColor(b.th.TextMuted, opacity)
		for i := range p.Lines {
			line := &p.Lines[i]
			b.addGlyphs(sc, line, tx, ty+line.Baseline, st.Size, 1, col)
		}
		sc.PopClip()
	}
}

func (w *windowRuntime) setHeadlessHostSnapshot(id string, img image.Image) {
	full := w.resolveHostID(nil, id)
	if st := w.hosts[full]; st != nil {
		if st.snapImg == nil {
			st.snapImg = NewImage(img)
		} else {
			st.snapImg.Update(img)
		}
		w.markDirty()
	}
}

// --- package-internal headless helpers for tests ---

func (h *Headless) hostSpecs() []platform.HostSpec {
	var out []platform.HostSpec
	h.do(func() {
		out = slices.Clone(h.w.lastHosts)
	})
	return out
}

func (h *Headless) hostSpec(id string) (platform.HostSpec, bool) {
	var spec platform.HostSpec
	var ok bool
	h.do(func() {
		full := h.w.resolveHostID(nil, id)
		for _, s := range h.w.lastHosts {
			if s.ID == full || s.ID == id {
				spec, ok = s, true
				return
			}
		}
	})
	return spec, ok
}

func (h *Headless) hostCommands(id string) []platform.WebViewCommand {
	var out []platform.WebViewCommand
	h.do(func() {
		full := h.w.resolveHostID(nil, id)
		if cw, ok := h.w.plat.(*headlessCompositedWindow); ok {
			out = slices.Clone(cw.commands[full])
			return
		}
		if st := h.w.hosts[full]; st != nil {
			out = slices.Clone(st.headlessCmds)
		}
	})
	return out
}

func (h *Headless) hostURL(id string) string {
	var u string
	h.do(func() {
		full := h.w.resolveHostID(nil, id)
		if st := h.w.hosts[full]; st != nil {
			u = st.currentURL
		}
	})
	return u
}

func (h *Headless) hostSyncCount() int {
	var n int
	h.do(func() { n = h.w.syncCalls })
	return n
}

func (h *Headless) emitHostEvent(id string, ev platform.WebViewEvent) {
	h.do(func() {
		full := h.w.resolveHostID(nil, id)
		h.w.hostEvent(full, ev)
	})
	h.Settle()
}

func (h *Headless) nextFrame() {
	h.do(func() {
		h.w.invalidate(h.w.root)
	})
	h.Settle()
}

func (w *windowRuntime) releaseHostImages(keys []uint64) {
	if len(keys) != 0 {
		if r, ok := w.surface.(interface{ releaseImages([]uint64) }); ok {
			r.releaseImages(keys)
		}
	}
}
