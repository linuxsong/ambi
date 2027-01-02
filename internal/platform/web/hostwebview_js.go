//go:build js && wasm

package web

import (
	"math"
	"syscall/js"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

func (p webHostSyncPatch) toJSMap() map[string]any {
	upserts := make([]any, len(p.upserts))
	for i := range p.upserts {
		u := &p.upserts[i]
		upserts[i] = map[string]any{
			"id":           u.id,
			"gen":          float64(u.gen),
			"x":            float64(u.x),
			"y":            float64(u.y),
			"w":            float64(u.w),
			"h":            float64(u.h),
			"clipX":        float64(u.clipX),
			"clipY":        float64(u.clipY),
			"clipW":        float64(u.clipW),
			"clipH":        float64(u.clipH),
			"order":        float64(u.order),
			"mode":         float64(u.mode),
			"visible":      u.visible,
			"disabled":     u.disabled,
			"cutoutHidden": u.cutoutHidden,
			"focus":        u.focus,
		}
	}
	removes := make([]any, len(p.removes))
	for i, id := range p.removes {
		removes[i] = id
	}
	return map[string]any{
		"syncSeq":       float64(p.syncSeq),
		"clearAll":      p.clearAll,
		"windowVisible": p.windowVisible,
		"recoveryEpoch": float64(p.recoveryEpoch),
		"upserts":       upserts,
		"removes":       removes,
	}
}

func (c webHostWireCmd) toJSMap() map[string]any {
	return map[string]any{
		"hostID":       c.hostID,
		"gen":          float64(c.gen),
		"cmd":          c.cmd,
		"url":          c.url,
		"targetOrigin": c.targetOrigin,
		"data":         c.data,
	}
}

// SupportsHost reports runtime host support on Web: only HostWebView is supported.
func (w *Window) SupportsHost(kind platform.HostKind) bool {
	return w != nil && !w.closed && kind == platform.HostWebView
}

// HostIsComposited reports false on Web because controlled iframes use native
// browser compositing rather than ambi GPU textures.
func (w *Window) HostIsComposited(platform.HostKind) bool { return false }

func (w *Window) hostsLive() bool {
	return w != nil && !w.closed && !w.plat.quitRequested.Load()
}

// SyncHosts reconciles Worker-side host specifications and emits an incremental
// patch to the main-thread iframe owner without mirroring DOM state in Go.
func (w *Window) SyncHosts(specs []platform.HostSpec) {
	if !w.hostsLive() {
		return
	}
	patch, send, rejected := w.hosts.planSync(specs, w.acceptsInput(), w.plat.recoveryEpoch)
	if send {
		w.plat.callHostSafe("syncHosts", patch.toJSMap())
	}
	for i := range rejected {
		ev := rejected[i]
		w.plat.Post(func() {
			w.deliverRejectedHostEvent(ev)
		})
	}
}

func (w *Window) deliverRejectedHostEvent(ev rejectedHostEvent) {
	if !w.hostsLive() {
		return
	}
	e := w.hosts.entries[ev.id]
	if e == nil || !e.rejected || e.gen != ev.gen {
		return
	}
	w.handler.HostEvent(ev.id, ev.event)
}

func (w *Window) syncHostsWindowVisibility() {
	if !w.hostsLive() {
		return
	}
	patch, send := w.hosts.setWindowVisible(w.acceptsInput(), w.plat.recoveryEpoch)
	if send {
		w.plat.callHostSafe("syncHosts", patch.toJSMap())
	}
}

func (w *Window) closeAllHosts() {
	patch, send := w.hosts.takeClearAll(w.plat.recoveryEpoch)
	if send {
		w.plat.callHostSafe("syncHosts", patch.toJSMap())
	}
}

// HostCommand executes the supported HostWebView v1 command subset (Navigate,
// PostMessage, Close) and explicitly returns platform.ErrUnsupported for
// unsupported commands such as Eval, Back, Reload, Reply, OptionSelect, and ContextAction.
func (w *Window) HostCommand(id string, cmd any) error {
	if !w.hostsLive() {
		return platform.ErrCanceled
	}
	wvCmd, ok := cmd.(platform.WebViewCommand)
	if !ok {
		return platform.ErrUnsupported
	}
	switch wvCmd.Kind {
	case platform.WebViewCmdNavigate:
		return w.execHostNavigate(id, wvCmd.URL)
	case platform.WebViewCmdPostMessage:
		wireCmd, err := w.hosts.planPostMessage(id, wvCmd.Data)
		if err != nil {
			return err
		}
		w.plat.callHostSafe("hostCommand", wireCmd.toJSMap())
		return nil
	case platform.WebViewCmdClose:
		if wireCmd, send := w.hosts.planClose(id); send {
			w.plat.callHostSafe("hostCommand", wireCmd.toJSMap())
		}
		return nil
	case platform.WebViewCmdEval,
		platform.WebViewCmdBack,
		platform.WebViewCmdReload,
		platform.WebViewCmdReply,
		platform.WebViewCmdOptionSelect,
		platform.WebViewCmdContextAction:
		return platform.ErrUnsupported
	default:
		return platform.ErrUnsupported
	}
}

func (w *Window) execHostNavigate(id, rawURL string) error {
	entry, gen, err := w.hosts.resolveNavigateTarget(id)
	if err != nil {
		return err
	}
	var allowFn func(string) bool
	if policy, ok := w.handler.(platform.HostNavigationPolicy); ok {
		allowFn = func(u string) bool {
			return policy.HostAllowNavigation(id, u)
		}
	}
	normalized, origin, err := validateWebViewURL(rawURL, allowFn)
	if err != nil {
		return err
	}
	if !w.hostsLive() {
		return platform.ErrCanceled
	}
	wireCmd, err := w.hosts.commitNavigate(id, entry, gen, normalized, origin)
	if err != nil {
		return err
	}
	w.plat.callHostSafe("hostCommand", wireCmd.toJSMap())
	return nil
}

// HostSnapshot returns a zero HostImage because Web iframes cannot be captured
// into ambi GPU textures.
func (w *Window) HostSnapshot(string) platform.HostImage { return platform.HostImage{} }

func isValidJSFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func readBoundedJSString(v js.Value, maxBytes int) (string, bool) {
	if v.Type() != js.TypeString {
		return "", false
	}
	// Check JS UTF-16 length before copying into Go memory; for all strings
	// utf8ByteLen >= utf16Len (including U+FFFD replacement for lone surrogates).
	// Box via Object(v) because syscall/js forbids Value.Length/Get on js.TypeString.
	boxed := js.Global().Get("Object").Invoke(v)
	lenVal := boxed.Get("length")
	if lenVal.Type() != js.TypeNumber {
		return "", false
	}
	rawLen := lenVal.Float()
	if !isValidJSFloat(rawLen) || rawLen < 0 || rawLen > float64(maxBytes) {
		return "", false
	}
	s := v.String()
	if len(s) > maxBytes || !utf8.ValidString(s) {
		return "", false
	}
	return s, true
}

func parseJSHostEvent(v js.Value) (webHostWireEvent, int, bool) {
	if !isHostObject(v) {
		return webHostWireEvent{}, 0, false
	}
	idVal := v.Get("hostID")
	kindVal := v.Get("kind")
	if idVal.Type() != js.TypeString || kindVal.Type() != js.TypeNumber {
		return webHostWireEvent{}, 0, false
	}
	gen, ok := parseSafeJSUint(v.Get("gen"), 1)
	if !ok {
		return webHostWireEvent{}, 0, false
	}
	rawKind := kindVal.Float()
	if !isValidJSFloat(rawKind) || math.Trunc(rawKind) != rawKind || rawKind < 1 || rawKind > 255 {
		return webHostWireEvent{}, 0, false
	}
	hostID, ok := readBoundedJSString(idVal, MaxHostIDBytes)
	if !ok || !isValidHostID(hostID) {
		return webHostWireEvent{}, 0, false
	}
	ev := webHostWireEvent{
		hostID: hostID,
		gen:    gen,
		kind:   platform.WebViewEventKind(uint8(rawKind)),
	}
	if u := v.Get("url"); u.Type() == js.TypeString {
		s, ok := readBoundedJSString(u, MaxWebViewURLBytes)
		if !ok {
			return webHostWireEvent{}, 0, false
		}
		ev.url = s
	}
	if d := v.Get("data"); d.Type() == js.TypeString {
		s, ok := readBoundedJSString(d, MaxWebViewMessageBytes)
		if !ok {
			return webHostWireEvent{}, 0, false
		}
		ev.data = s
	}
	if o := v.Get("origin"); o.Type() == js.TypeString {
		s, ok := readBoundedJSString(o, MaxWebViewURLBytes)
		if !ok {
			return webHostWireEvent{}, 0, false
		}
		ev.origin = s
	}
	if dl := v.Get("delta"); dl.Type() == js.TypeNumber {
		rawDelta := dl.Float()
		if !isValidJSFloat(rawDelta) || math.Trunc(rawDelta) != rawDelta || rawDelta < -1 || rawDelta > 1 {
			return webHostWireEvent{}, 0, false
		}
		ev.delta = int(rawDelta)
	}
	estBytes := len(ev.hostID) + len(ev.url) + len(ev.data) + len(ev.origin) + 32
	return ev, estBytes, true
}

func (w *Window) handleHostEvent(wireEv webHostWireEvent) {
	if !w.hostsLive() {
		return
	}
	id, ev, valid := w.hosts.resolveInboundEvent(wireEv)
	if !valid {
		return
	}
	w.handler.HostEvent(id, ev)
}

func (p *Platform) handleJSHost(args []js.Value) any {
	if p == nil || p.state.Load() != platRunning || p.quitRequested.Load() || len(args) < 1 {
		return nil
	}
	wireEv, estBytes, ok := parseJSHostEvent(args[0])
	if !ok {
		return nil
	}
	enqueued := false
	p.mu.Lock()
	if p.state.Load() == platRunning && !p.quitRequested.Load() &&
		p.hostQueueCount < MaxHostEventQueueLen &&
		estBytes <= MaxHostEventQueueBytes-p.hostQueueBytes {
		p.inQueue = append(p.inQueue, inboundItem{
			kind:     inboundHostEvent,
			hostEv:   wireEv,
			estBytes: estBytes,
		})
		p.hostQueueCount++
		p.hostQueueBytes += estBytes
		enqueued = true
	}
	p.mu.Unlock()
	if enqueued {
		p.signalWakeup()
	}
	return nil
}
