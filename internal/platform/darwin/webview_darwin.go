//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"fmt"
	"image"
	"math"
	"runtime"
	"slices"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

var (
	errWebHostClosed = errors.New("darwin: WebView host is closed")
	webKitOnce       sync.Once
	webKitErr        error
	webClipClass     objc.Class
	webClips         = map[objc.ID]*webHost{}
	webInit          func(objc.ID, objc.SEL, nsRect, objc.ID) objc.ID
)

func loadWebKit() error {
	webKitOnce.Do(func() {
		_, webKitErr = purego.Dlopen("/System/Library/Frameworks/WebKit.framework/WebKit", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if webKitErr != nil {
			return
		}
		lib, err := purego.Dlopen(pathObjC, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			webKitErr = err
			return
		}
		cg, err := purego.Dlopen(pathCG, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			webKitErr = err
			return
		}
		purego.RegisterLibFunc(&webPathCreate, cg, "CGPathCreateMutable")
		purego.RegisterLibFunc(&webPathAddRect, cg, "CGPathAddRect")
		purego.RegisterLibFunc(&webPathAddRoundedRect, cg, "CGPathAddRoundedRect")
		purego.RegisterLibFunc(&webPathRelease, cg, "CGPathRelease")
		purego.RegisterLibFunc(&webImageWidth, cg, "CGImageGetWidth")
		purego.RegisterLibFunc(&webImageHeight, cg, "CGImageGetHeight")
		purego.RegisterLibFunc(&webColorSpaceCreateWithName, cg, "CGColorSpaceCreateWithName")
		purego.RegisterLibFunc(&webColorSpaceRelease, cg, "CGColorSpaceRelease")
		if webColorSpaceSRGB, err = loadPointer(cg, "kCGColorSpaceSRGB"); err != nil {
			webKitErr = err
			return
		}
		purego.RegisterLibFunc(&webBitmapCreate, cg, "CGBitmapContextCreate")
		purego.RegisterLibFunc(&webDrawImage, cg, "CGContextDrawImage")
		purego.RegisterLibFunc(&webContextRelease, cg, "CGContextRelease")
		purego.RegisterLibFunc(&webInit, lib, "objc_msgSend")
		webClipClass, webKitErr = registerClassGuarded("AmbiWebClip", objc.GetClass("NSView"), nil, []objc.MethodDef{
			{Cmd: sel("isFlipped"), Fn: func(objc.ID, objc.SEL) bool { return true }},
			{Cmd: sel("hitTest:"), Fn: func(self objc.ID, cmd objc.SEL, point nsPoint) objc.ID {
				if h := webClips[self]; h == nil || !h.webInteractive() {
					return 0
				}
				return webClipHit(&objcSuper{receiver: self, class: webClipClass}, cmd, point)
			}},
		})
		purego.RegisterLibFunc(&webClipHit, lib, "objc_msgSendSuper2")
		if webKitErr == nil {
			webKitErr = registerWebDelegate()
		}
	})
	return webKitErr
}

var webClipHit func(*objcSuper, objc.SEL, nsPoint) objc.ID

type webHost struct {
	w                  *window
	spec               platform.HostSpec
	container          objc.ID
	view               objc.ID
	content, delegate  objc.ID
	lastURL, lastTitle string

	mask              objc.ID // retained by the container layer while installed
	hole, maskBounds  nsRect
	holeRadius        float64
	capture           webCaptureRect
	serial            uint64
	ready, composited bool
	snapshot          platform.HostImage
	displayed         platform.Image
	buffers           [2]*image.RGBA
	blocks            map[objc.Block]struct{}

	// pending is the last Navigate URL until a main-frame commit or its own
	// provisional failure; pendingNav is its retained WKNavigation.
	pending    string
	pendingNav objc.ID
	terminated bool // the web content process ended; cleared when a load starts

	// Pending dialog and file chooser requests (webview_dialog_darwin.go).
	requests    map[uint64]webRequest
	nextRequest uint64
}

func (w *window) SupportsHost(kind platform.HostKind) bool {
	return kind == platform.HostWebView
}

var _ platform.WebsiteData = (*app)(nil)

type webDataClearRequest struct {
	done func(error)
}

func (a *app) webDataActive() bool {
	return a != nil && !a.shuttingDown && !a.dead.Load()
}

func (w *window) webActive() bool {
	if w == nil || w.closed || w.destroyed {
		return false
	}
	return w.app == nil || w.app.webDataActive()
}

func (a *app) startWebDataClear(done func(error)) *webDataClearRequest {
	req := &webDataClearRequest{done: done}
	if a.webDataClears == nil {
		a.webDataClears = make(map[*webDataClearRequest]struct{})
	}
	a.webDataClears[req] = struct{}{}
	return req
}

func (a *app) settleWebDataClear(req *webDataClearRequest, err error) {
	if a == nil || req == nil {
		return
	}
	if _, live := a.webDataClears[req]; !live {
		return
	}
	delete(a.webDataClears, req)
	if req.done != nil {
		done := req.done
		req.done = nil
		done(err)
	}
}

func (a *app) cancelAllWebDataClears() {
	if a == nil || len(a.webDataClears) == 0 {
		return
	}
	a.enterCallback()
	defer a.leaveCallback()
	reqs := make([]*webDataClearRequest, 0, len(a.webDataClears))
	for req := range a.webDataClears {
		reqs = append(reqs, req)
	}
	for _, req := range reqs {
		a.settleWebDataClear(req, errWebHostClosed)
	}
}

func (a *app) finishClearWebsiteData(req *webDataClearRequest) {
	a.enterCallback()
	defer a.leaveCallback()
	assertMain("ClearWebsiteData completion")
	var err error
	if !a.webDataActive() {
		err = errWebHostClosed
	}
	a.settleWebDataClear(req, err)
}

func (a *app) settleInactiveWebDataClear(done func(error)) {
	if done == nil {
		return
	}
	if a != nil && a.running && !a.dead.Load() {
		req := a.startWebDataClear(done)
		a.Post(func() {
			a.settleWebDataClear(req, errWebHostClosed)
		})
		return
	}
	// Once the native run loop has stopped or been marked dead, posted
	// callbacks can no longer drain; settle synchronously on the main thread
	// as a fallback so callers waiting on done never hang.
	if a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	done(errWebHostClosed)
}

func (a *app) ClearWebsiteData(done func(error)) {
	assertMain("ClearWebsiteData")
	if !a.webDataActive() {
		a.settleInactiveWebDataClear(done)
		return
	}
	req := a.startWebDataClear(done)
	if err := loadWebKit(); err != nil {
		a.Post(func() {
			a.settleWebDataClear(req, err)
		})
		return
	}
	withPool(func() {
		dataStore := class("WKWebsiteDataStore")
		store := send(dataStore, "defaultDataStore")
		types := send(dataStore, "allWebsiteDataTypes")
		since := send(class("NSDate"), "distantPast")
		block := newGuardedBlock(func(b objc.Block) {
			defer b.Release()
			a.finishClearWebsiteData(req)
		})
		send(store, "removeDataOfTypes:modifiedSince:completionHandler:", types, since, block)
	})
}

func (w *window) makeWebHost(s platform.HostSpec) (*webHost, error) {
	if err := loadWebKit(); err != nil {
		return nil, err
	}
	config := send(class("WKWebViewConfiguration"), "new")
	defer send(config, "release")
	cfg, _ := s.Config.(platform.WebViewConfig)
	// Select the default store explicitly to make persistence intentional (ADR-013).
	store := "defaultDataStore"
	if cfg.Ephemeral {
		store = "nonPersistentDataStore"
	}
	send(config, "setWebsiteDataStore:", send(class("WKWebsiteDataStore"), store))
	// window.open without a user gesture gets null without asking the delegate.
	send(send(config, "preferences"), "setJavaScriptCanOpenWindowsAutomatically:", false)
	content := send(class("WKUserContentController"), "new")
	send(config, "setUserContentController:", content)
	webUserScript(content, webPageBridge)
	webUserScript(content, cfg.Script)
	container := send(objc.ID(webClipClass), "new")
	send(container, "setWantsLayer:", true)
	send(send(container, "layer"), "setMasksToBounds:", true)
	send(container, "setHidden:", true)
	view := webInit(send(class("WKWebView"), "alloc"), sel("initWithFrame:configuration:"), nsRect{}, config)
	if view == 0 {
		send(content, "release")
		send(container, "release")
		return nil, fmt.Errorf("darwin: WKWebView creation failed")
	}
	h := &webHost{w: w, spec: s, container: container, view: view, content: content}
	h.installDelegate(content)
	h.installFocusScript()
	webClips[container] = h
	send(container, "addSubview:", view)
	send(w.view, "addSubview:", container)
	return h, nil
}

func (h *webHost) destroy() {
	if h == nil {
		return
	}
	if h.isFirstResponder() {
		h.w.setWebResponder(h.w.view)
	}
	if h.w != nil && h.w.observedWebFocus == h {
		h.w.observedWebFocus = nil
	}
	view, container := h.view, h.container
	if container != 0 {
		delete(webClips, container)
	}
	// Detach delegate, KVO, routing tables, handles, and snapshot generation
	// before completing pending dialog/file chooser handlers so WebKit or
	// reentrant callbacks cannot observe a live view or deliver stale events.
	h.removeDelegate()
	h.view, h.container = 0, 0
	h.clearSnapshot()
	h.cancelRequests()
	h.clearPending()
	if view != 0 {
		send(view, "stopLoading")
	}
	for b := range h.blocks {
		h.releaseBlock(b)
	}
	if container != 0 {
		send(container, "removeFromSuperview")
	}
	if view != 0 {
		send(view, "removeFromSuperview")
		send(view, "release")
	}
	if container != 0 {
		send(container, "release")
	}
}

type webHostFailure struct {
	gen    uint64
	config any // HostSpec.Config, compared exactly as for a live host
}

func (w *window) SyncHosts(specs []platform.HostSpec) {
	assertMain("Window.SyncHosts")
	if !w.webActive() {
		return
	}
	w.syncWebHosts(specs, w.makeWebHost)
}

func (w *window) syncWebHosts(specs []platform.HostSpec, makeHost func(platform.HostSpec) (*webHost, error)) {
	var axChanged bool
	for id, h := range w.webHosts {
		i := slices.IndexFunc(specs, func(s platform.HostSpec) bool { return s.ID == id && s.Kind == platform.HostWebView })
		if i < 0 || specs[i].Config != h.spec.Config {
			axChanged = axChanged || h.webAXVisible()
			delete(w.webHosts, id)
			h.destroy()
		}
	}
	for id, failure := range w.failedHosts {
		if !slices.ContainsFunc(specs, func(s platform.HostSpec) bool {
			return s.ID == id && s.Kind == platform.HostWebView && s.Config == failure.config
		}) {
			delete(w.failedHosts, id)
		}
	}
	ordered := make([]*webHost, 0, len(specs))
	for _, s := range specs {
		if _, failed := w.failedHosts[s.ID]; s.Kind != platform.HostWebView || failed {
			continue
		}
		h := w.webHosts[s.ID]
		if h == nil {
			var err error
			h, err = makeHost(s)
			if err != nil {
				if w.failedHosts == nil {
					w.failedHosts = make(map[string]webHostFailure)
				}
				w.failedHostGen++
				id, gen := s.ID, w.failedHostGen
				w.failedHosts[id] = webHostFailure{gen: gen, config: s.Config}
				w.app.Post(func() {
					if w.live() && w.webActive() && w.failedHosts[id].gen == gen {
						w.h.HostEvent(id, platform.WebViewEvent{Kind: platform.WebViewEventLoad, Err: err})
					}
				})
				continue
			}
			if w.webHosts == nil {
				w.webHosts = make(map[string]*webHost)
			}
			w.webHosts[s.ID] = h
			axChanged = axChanged || h.webAXVisible()
		}
		visible := webAXVisible(&s)
		if h.webAXVisible() != visible {
			axChanged = true
			// Hiding a first-responder subview can cause AppKit to move
			// focus to NSWindow. Return it to the content view beforehand
			// so accessibility can report the next drawn control's focus.
			if !visible && w.webResponder() == h {
				w.setWebResponder(w.view)
			}
		}
		h.setGeometry(s)
		h.spec = s
		h.show(s)
		h.refreshSnapshot()
		ordered = append(ordered, h)
	}
	slices.SortStableFunc(ordered, func(a, b *webHost) int { return a.spec.Order - b.spec.Order })
	if !slices.Equal(ordered, w.webOrder) {
		for _, h := range ordered {
			// Adding a subview already attached to this parent moves it to front.
			send(w.view, "addSubview:positioned:relativeTo:", h.container, int64(1), objc.ID(0))
		}
		w.webOrder = ordered
		if w.accessKit != nil {
			axChanged = true
		}
	}
	w.watchWebFocus(len(ordered) != 0)
	if len(ordered) != 0 {
		w.syncWebFocus()
	}
	if axChanged {
		w.notifyWebHostsAXChanged()
	}
	if len(ordered) == 0 {
		w.resetWebTransaction()
	}
}

func (w *window) resetWebTransaction() {
	if w.webTransaction {
		if w.layer != 0 {
			send(w.layer, "setPresentsWithTransaction:", false)
		}
		w.webTransaction = false
	}
}

func (w *window) notifyWebHostsAXChanged() {
	if w.ax.disabled {
		return
	}
	if kit := w.accessKit; kit != nil {
		kit.hostsChanged = true
		w.scheduleAccessKitUpdate()
		return
	}
	if w.ax.active && w.ax.root != nil {
		w.ax.updateNeeded = true
		w.scheduleAXFlush()
	}
}

func alignWebRect(r platform.Rect, scale float64) nsRect {
	round := func(x float64) float64 { return math.Round(x*scale) / scale }
	x, y := round(float64(r.X)), round(float64(r.Y))
	return nsRect{
		Origin: nsPoint{X: x, Y: y},
		Size:   nsSize{W: round(float64(r.X)+float64(r.W)) - x, H: round(float64(r.Y)+float64(r.H)) - y},
	}
}

func (h *webHost) setGeometry(s platform.HostSpec) {
	if s.Clip.Empty() {
		send(h.container, "setHidden:", true)
		return
	}
	clip, bounds := alignWebRect(s.Clip, h.w.scale), alignWebRect(s.Rect, h.w.scale)
	clipChanged := msgRect(h.container, sel("frame")) != clip
	if clipChanged {
		send(h.container, "setFrame:", clip)
	}
	// Both the parent and the clipping container have flipped coordinates.
	bounds.Origin.X -= clip.Origin.X
	bounds.Origin.Y -= clip.Origin.Y
	boundsChanged := msgRect(h.view, sel("frame")) != bounds
	if boundsChanged {
		send(h.view, "setFrame:", bounds)
	}
	if clipChanged || boundsChanged {
		h.w.invalidateWebIME()
	}
}

func (w *window) HostCommand(id string, cmd any) error {
	assertMain("Window.HostCommand")
	h := w.webHosts[id]
	command, ok := cmd.(platform.WebViewCommand)
	if h == nil || !ok {
		return platform.ErrUnsupported
	}
	if command.Kind == platform.WebViewCmdClose {
		visible := h.webAXVisible()
		delete(w.webHosts, id)
		w.webOrder = slices.DeleteFunc(w.webOrder, func(item *webHost) bool { return item == h })
		h.destroy()
		w.watchWebFocus(len(w.webHosts) != 0)
		if visible {
			w.notifyWebHostsAXChanged()
		}
		if len(w.webHosts) == 0 {
			w.resetWebTransaction()
		}
		return nil
	}
	if !w.webActive() || h.view == 0 {
		return errWebHostClosed
	}
	switch command.Kind {
	case platform.WebViewCmdNavigate:
		return h.navigate(command.URL)
	case platform.WebViewCmdBack:
		send(h.view, "goBack")
	case platform.WebViewCmdReload:
		return h.reload()
	case platform.WebViewCmdEval:
		h.eval(command.JS, command.ReqID)
	case platform.WebViewCmdPostMessage:
		h.postMessage(command.Data)
	case platform.WebViewCmdReply:
		h.reply(command.ReqID, command.OK, command.Text, command.Paths)
	default:
		return platform.ErrUnsupported
	}
	return nil
}

func (w *window) HostSnapshot(id string) platform.HostImage {
	assertMain("Window.HostSnapshot")
	if h := w.webHosts[id]; h != nil {
		return h.snapshot
	}
	return platform.HostImage{}
}

func (w *window) CaptureHost(id string, done func(platform.HostImage)) {
	assertMain("Window.CaptureHost")
	if done == nil {
		return
	}
	h := w.webHosts[id]
	if !w.webActive() || h == nil || h.view == 0 || h.spec.Clip.Empty() || sendBool(h.container, "isHidden") {
		done(platform.HostImage{})
		return
	}
	s := h.spec
	capture := s
	capture.Occlude = s.Clip
	r := h.captureRect(capture).rect
	h.takeSnapshot(r, func(img objc.ID) {
		if img == 0 || !w.webActive() || h.view == 0 || h.spec.Clip != s.Clip || h.spec.Rect != s.Rect {
			done(platform.HostImage{})
			return
		}
		var buffer *image.RGBA
		if pixels := webSnapshotPixels(img, &buffer); pixels != nil {
			done(platform.HostImage{Pixels: pixels, Region: r})
		} else {
			done(platform.HostImage{})
		}
	})
}

// hostTransactions enables the transaction presentation path for comparisons.
// The default submits geometry before rendering without waiting for Metal.
var hostTransactions bool

var (
	_ platform.InlinePresentationRequirement = (*app)(nil)
	_ platform.InlinePresentationRequirement = (*window)(nil)
)

// RequiresInlinePresentation reports whether synchronous UI-thread
// CATransaction presentation is currently enabled.
func (*app) RequiresInlinePresentation() bool { return hostTransactions }

// RequiresInlinePresentation reports whether this window requires synchronous
// UI-thread CATransaction presentation.
func (*window) RequiresInlinePresentation() bool { return hostTransactions }

func (w *window) BeginHostFrame(specs []platform.HostSpec) func(bool) {
	assertMain("Window.BeginHostFrame")
	if !w.webActive() || len(w.webHosts) == 0 {
		return nil
	}
	transaction := false
	if hostTransactions {
		transaction = slices.ContainsFunc(specs, func(s platform.HostSpec) bool { return s.Mode == platform.HostLive })
	}
	if w.webTransaction != transaction {
		send(w.layer, "setPresentsWithTransaction:", transaction)
		w.webTransaction = transaction
	}
	if transaction {
		send(class("CATransaction"), "begin")
		send(class("CATransaction"), "setDisableActions:", true)
	}
	for id, h := range w.webHosts {
		if h == nil || h.view == 0 {
			continue
		}
		i := slices.IndexFunc(specs, func(s platform.HostSpec) bool { return s.ID == id })
		if i < 0 || specs[i].Config != h.spec.Config {
			send(h.container, "setHidden:", true)
			continue
		}
		h.setGeometry(specs[i])
		h.show(specs[i])
	}
	return func(presented bool) {
		if transaction {
			send(class("CATransaction"), "commit")
		}
		if !w.webActive() {
			return
		}
		if !presented {
			for _, h := range w.webHosts {
				if h == nil || h.view == 0 {
					continue
				}
				h.setGeometry(h.spec)
				h.show(h.spec)
			}
			return
		}
		for _, s := range specs {
			h := w.webHosts[s.ID]
			if h == nil || h.view == 0 || h.spec.Config != s.Config {
				continue
			}
			switch s.Mode {
			case platform.HostLive:
				if h.snapshot.Pixels != nil {
					h.clearSnapshot()
					h.snapshotEvent()
				}
			case platform.HostSnapshot:
				if h.spec.Mode == platform.HostSnapshot {
					h.refreshSnapshot()
				}
				if !h.composited && h.ready && h.capture == h.captureRect(s) {
					h.composited = true
					h.displayed = h.snapshot.Pixels
					h.snapshotEvent()
				}
			}
		}
	}
}

func (h *webHost) show(s platform.HostSpec) {
	hidden := s.Mode == platform.HostHidden || s.Clip.Empty()
	var hole nsRect
	var radius float64
	if s.Mode == platform.HostLive && !s.Cutout.Empty() {
		// A dialog card: mask it out now, without a snapshot.
		hole = webRelativeRect(intersectWebRect(s.Cutout, s.Clip), s.Clip, h.w.scale)
		radius = float64(s.CutoutRadius)
	} else if s.Mode == platform.HostSnapshot && h.composited && h.capture == h.captureRect(s) {
		if h.snapshot.Pixels == nil || s.Occlude == s.Clip {
			hidden = true
		} else {
			hole = webRelativeRect(s.Occlude, s.Clip, h.w.scale)
		}
	}
	if !hidden {
		h.setHole(hole, radius)
	}
	if sendBool(h.container, "isHidden") != hidden {
		send(h.container, "setHidden:", hidden)
	}
}

// webRelativeRect aligns r and makes it relative to the aligned clip.
func webRelativeRect(r, clip platform.Rect, scale float64) nsRect {
	out, c := alignWebRect(r, scale), alignWebRect(clip, scale)
	out.Origin.X -= c.Origin.X
	out.Origin.Y -= c.Origin.Y
	return out
}

func intersectWebRect(a, b platform.Rect) platform.Rect {
	x0, y0 := max(a.X, b.X), max(a.Y, b.Y)
	x1, y1 := min(a.X+a.W, b.X+b.W), min(a.Y+a.H, b.Y+b.H)
	if x1 <= x0 || y1 <= y0 {
		return platform.Rect{}
	}
	return platform.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func (h *webHost) setHole(hole nsRect, radius float64) {
	layer := send(h.container, "layer")
	if hole.Size.W <= 0 || hole.Size.H <= 0 {
		if h.mask != 0 {
			send(layer, "setMask:", objc.ID(0))
			h.mask = 0
		}
		return
	}
	bounds := msgRect(h.container, sel("bounds"))
	// CoreGraphics requires corners that fit the rectangle.
	radius = max(0, min(radius, hole.Size.W/2, hole.Size.H/2))
	if hole == h.hole && radius == h.holeRadius && bounds == h.maskBounds && h.mask != 0 {
		return
	}
	h.hole, h.holeRadius, h.maskBounds = hole, radius, bounds
	send(class("CATransaction"), "begin")
	send(class("CATransaction"), "setDisableActions:", true)
	defer send(class("CATransaction"), "commit")
	// The mask path uses the flipped clipping container's coordinates.
	path := webPathCreate()
	defer webPathRelease(path)
	webPathAddRect(path, 0, bounds)
	if radius > 0 {
		webPathAddRoundedRect(path, 0, hole, radius, radius)
	} else {
		webPathAddRect(path, 0, hole)
	}
	if h.mask == 0 {
		h.mask = send(class("CAShapeLayer"), "layer")
		send(h.mask, "setFillRule:", nsString("even-odd"))
		send(layer, "setMask:", h.mask)
	}
	send(h.mask, "setFrame:", bounds)
	send(h.mask, "setPath:", path)
}

type webCaptureRect struct {
	rect  platform.Rect
	scale float64
}

func (h *webHost) captureRect(s platform.HostSpec) webCaptureRect {
	r := alignWebRect(s.Occlude, h.w.scale)
	b := alignWebRect(s.Rect, h.w.scale)
	return webCaptureRect{platform.Rect{
		X: float32(r.Origin.X - b.Origin.X), Y: float32(r.Origin.Y - b.Origin.Y),
		W: float32(r.Size.W), H: float32(r.Size.H),
	}, h.w.scale}
}

func (h *webHost) clearSnapshot() {
	h.serial++
	h.capture = webCaptureRect{}
	h.snapshot = platform.HostImage{}
	h.ready, h.composited = false, false
}

func (h *webHost) snapshotEvent() {
	h.w.app.Post(func() {
		if h.view != 0 && h.w.live() && h.w.webActive() {
			h.w.h.HostEvent(h.spec.ID, platform.WebViewEvent{Kind: platform.WebViewEventSnapshot})
		}
	})
}

func (h *webHost) refreshSnapshot() {
	if h.spec.Mode != platform.HostSnapshot {
		// Live keeps its fallback pixels until presentation. A pending or
		// failed capture has no such frame to retire, and a hidden host may
		// never present. Invalidate the crop before it can be requested again.
		if h.capture != (webCaptureRect{}) && (h.snapshot.Pixels == nil || h.spec.Mode == platform.HostHidden) {
			h.clearSnapshot()
		}
		return
	}
	next := h.captureRect(h.spec)
	if next == h.capture {
		return
	}
	h.capture, h.snapshot = next, platform.HostImage{}
	h.ready, h.composited = false, false
	h.serial++
	serial := h.serial
	h.takeSnapshot(next.rect, func(img objc.ID) {
		if !h.w.webActive() || h.view == 0 || h.spec.Mode != platform.HostSnapshot || h.serial != serial {
			return
		}
		if img != 0 {
			slot := &h.buffers[0]
			if *slot != nil && *slot == h.displayed {
				slot = &h.buffers[1]
			}
			if pixels := webSnapshotPixels(img, slot); pixels != nil {
				h.snapshot = platform.HostImage{Region: next.rect, Pixels: pixels}
			}
		}
		h.ready = true
		// WebKit calls back on the UI thread. Snapshot events only
		// invalidate the frame, so request it before returning to AppKit.
		if h.w.live() && h.w.webActive() {
			h.w.h.HostEvent(h.spec.ID, platform.WebViewEvent{Kind: platform.WebViewEventSnapshot})
		}
	})
}

func (h *webHost) takeSnapshot(region platform.Rect, done func(objc.ID)) {
	assertMain("WKWebView.takeSnapshot")
	if h.dialogOpen() || region.Empty() || !h.w.webActive() || h.view == 0 {
		// Fail asynchronously like WebKit does: done may report a host event,
		// which must never run synchronously inside SyncHosts.
		if h.w != nil && h.w.app != nil {
			h.w.app.Post(func() { done(0) })
		}
		return
	}
	r := nsRect{Origin: nsPoint{X: float64(region.X), Y: float64(region.Y)}, Size: nsSize{W: float64(region.W), H: float64(region.H)}}
	if !sendBool(h.view, "isFlipped") {
		r.Origin.Y = msgRect(h.view, sel("bounds")).Size.H - r.Origin.Y - r.Size.H
	}
	cfg := send(class("WKSnapshotConfiguration"), "new")
	defer send(cfg, "release")
	send(cfg, "setRect:", r)
	block := h.newBlock(func(img, err objc.ID) {
		assertMain("WKWebView snapshot callback")
		if err != 0 {
			img = 0
		}
		done(img)
	})
	send(h.view, "takeSnapshotWithConfiguration:completionHandler:", cfg, block)
}

// Keep our retain until completion or destruction. WebKit has its own retain
// while the asynchronous call is outstanding, so a late callback can finish.
func (h *webHost) newBlock(fn func(objc.ID, objc.ID)) objc.Block {
	b := newGuardedBlock(func(b objc.Block, value, err objc.ID) {
		if h.w != nil && h.w.app != nil {
			h.w.app.enterCallback()
			defer h.w.app.leaveCallback()
		}
		defer h.releaseBlock(b)
		fn(value, err)
	})
	if h.blocks == nil {
		h.blocks = make(map[objc.Block]struct{})
	}
	h.blocks[b] = struct{}{}
	return b
}

func (h *webHost) releaseBlock(b objc.Block) {
	if _, ok := h.blocks[b]; ok {
		delete(h.blocks, b)
		b.Release()
	}
}

func createColorSpaceWithName(name uintptr, create func(uintptr) uintptr) uintptr {
	if name == 0 || create == nil {
		return 0
	}
	return create(name)
}

func createWebSRGBColorSpace() uintptr {
	return createColorSpaceWithName(webColorSpaceSRGB, webColorSpaceCreateWithName)
}

func webSnapshotPixels(img objc.ID, buffer **image.RGBA) *image.RGBA {
	cg := uintptr(send(img, "CGImageForProposedRect:context:hints:", uintptr(0), uintptr(0), uintptr(0)))
	if cg == 0 {
		return nil
	}
	width, height := int(webImageWidth(cg)), int(webImageHeight(cg))
	if width <= 0 || height <= 0 {
		return nil
	}
	size := width * height * 4
	if *buffer == nil {
		*buffer = new(image.RGBA)
	}
	rgba := *buffer
	if cap(rgba.Pix) < size {
		rgba.Pix = make([]byte, size)
	} else {
		rgba.Pix = rgba.Pix[:size]
		clear(rgba.Pix)
	}
	rgba.Rect, rgba.Stride = image.Rect(0, 0, width, height), width*4
	space := createWebSRGBColorSpace()
	if space == 0 {
		return nil
	}
	defer webColorSpaceRelease(space)
	ctx := webBitmapCreate(unsafe.Pointer(&rgba.Pix[0]), width, height, 8, rgba.Stride, space, 1) // premultiplied RGBA
	if ctx == 0 {
		return nil
	}
	webDrawImage(ctx, nsRect{Size: nsSize{W: float64(width), H: float64(height)}}, cg)
	webContextRelease(ctx)
	runtime.KeepAlive(rgba)
	return rgba
}

var (
	webPathCreate                 func() uintptr
	webPathAddRect                func(path, transform uintptr, rect nsRect)
	webPathAddRoundedRect         func(path, transform uintptr, rect nsRect, width, height float64)
	webPathRelease                func(uintptr)
	webImageWidth, webImageHeight func(uintptr) uintptr
	webColorSpaceSRGB             uintptr // CFStringRef (kCGColorSpaceSRGB)
	webColorSpaceCreateWithName   func(uintptr) uintptr
	webColorSpaceRelease          func(uintptr)
	webBitmapCreate               func(unsafe.Pointer, int, int, int, int, uintptr, uint32) uintptr
	webDrawImage                  func(uintptr, nsRect, uintptr)
	webContextRelease             func(uintptr)
)
