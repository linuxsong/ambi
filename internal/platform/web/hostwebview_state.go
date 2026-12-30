package web

import (
	"errors"
	"net"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	// MaxWebViewHosts bounds concurrent HostWebView registrations per window.
	MaxWebViewHosts = 64
	// MaxHostIDBytes bounds UTF-8 byte length of a HostSpec.ID.
	MaxHostIDBytes = 256
	// MaxWebViewURLBytes bounds UTF-8 byte length of a WebView navigation URL.
	MaxWebViewURLBytes = 8192
	// MaxWebViewMessageBytes bounds UTF-8 byte length of postMessage payloads.
	MaxWebViewMessageBytes = MaxTextPayloadBytes
	// MaxHostEventQueueLen bounds queued inbound host events in worker.mjs.
	MaxHostEventQueueLen = 256
	// MaxHostEventQueueBytes bounds total queued inbound host event bytes in worker.mjs.
	MaxHostEventQueueBytes = 256 * 1024
)

var (
	errWebViewNotFound         = errors.New("platform/web: unknown webview host id")
	errWebViewInvalidURL       = errors.New("platform/web: invalid webview url")
	errWebViewNavigationDenied = errors.New("platform/web: webview navigation denied")
	errWebViewNoOrigin         = errors.New("platform/web: webview has no navigated target origin")
	errWebViewMessageTooLarge  = errors.New("platform/web: webview message exceeds limit")
	errWebViewMessageInvalid   = errors.New("platform/web: invalid webview message")
)

type webHostWireSpec struct {
	id           string
	gen          uint64
	x, y, w, h   float32
	clipX, clipY float32
	clipW, clipH float32
	order        int
	mode         platform.HostMode
	visible      bool
	disabled     bool
	cutoutHidden bool
	focusReq     bool
}

type webHostSyncPatch struct {
	syncSeq  uint64
	clearAll bool
	upserts  []webHostWireSpec
	removes  []string
}

type webHostWireCmd struct {
	hostID       string
	gen          uint64
	cmd          string // "navigate", "postMessage", "close"
	url          string
	targetOrigin string
	data         string
}

type webHostWireEvent struct {
	hostID string
	gen    uint64
	kind   platform.WebViewEventKind
	url    string
	data   string
	origin string
	delta  int
}

type rejectedHostEvent struct {
	id    string
	event platform.WebViewEvent
}

type webHostEntry struct {
	id             string
	gen            uint64
	rejected       bool
	rejectedSent   bool
	rect           platform.Rect
	clip           platform.Rect
	mode           platform.HostMode
	order          int
	focus          bool
	disabled       bool
	windowHidden   bool
	cutout         platform.Rect
	lastWire       webHostWireSpec
	hasWire        bool
	lastURL        string
	expectedOrigin string
}

// webHostState owns the Worker-side requested host specs, monotonic host
// generations, and navigated origins without mirroring main-thread DOM state.
type webHostState struct {
	entries       map[string]*webHostEntry
	nextGen       uint64
	syncSeq       uint64
	windowVisible bool
	hasWinVis     bool
}

func (s *webHostState) allocGen() (uint64, bool) {
	if s.nextGen >= maxSafeJSInt {
		return 0, false
	}
	s.nextGen++
	return s.nextGen, true
}

func (s *webHostState) allocSyncSeq() (uint64, bool) {
	if s.syncSeq >= maxSafeJSInt {
		return 0, false
	}
	s.syncSeq++
	return s.syncSeq, true
}

func validateWebViewConfig(cfg any) error {
	if cfg == nil {
		return nil
	}
	switch v := cfg.(type) {
	case platform.WebViewConfig:
		if v.Script != "" || v.Ephemeral {
			return platform.ErrUnsupported
		}
		return nil
	case *platform.WebViewConfig:
		if v == nil {
			return nil
		}
		if v.Script != "" || v.Ephemeral {
			return platform.ErrUnsupported
		}
		return nil
	default:
		return platform.ErrUnsupported
	}
}

func hasASCIIControl(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func isAllowedWebScheme(scheme string) bool {
	return strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https")
}

func normalizeWebOrigin(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Host)
	if h, port, err := net.SplitHostPort(host); err == nil {
		if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
			if strings.Contains(h, ":") {
				host = "[" + h + "]"
			} else {
				host = h
			}
		}
	}
	return scheme + "://" + host
}

func parseWebViewURL(raw string) (string, string, error) {
	if raw == "" || len(raw) > MaxWebViewURLBytes || !utf8.ValidString(raw) || hasASCIIControl(raw) {
		return "", "", errWebViewInvalidURL
	}
	u, err := url.Parse(raw)
	if err != nil || !isAllowedWebScheme(u.Scheme) || u.Hostname() == "" {
		return "", "", errWebViewInvalidURL
	}
	return raw, normalizeWebOrigin(u), nil
}

func validateWebViewURL(raw string, allowFn func(string) bool) (string, string, error) {
	normalized, origin, err := parseWebViewURL(raw)
	if err != nil {
		return "", "", err
	}
	if allowFn != nil {
		if !allowFn(normalized) {
			return "", "", errWebViewNavigationDenied
		}
		return normalized, origin, nil
	}
	if !platform.DefaultWebNavigation(normalized) {
		return "", "", errWebViewNavigationDenied
	}
	return normalized, origin, nil
}

func sanitizeHostRect(r platform.Rect) platform.Rect {
	return platform.Rect{
		X: cleanFinite32(r.X),
		Y: cleanFinite32(r.Y),
		W: cleanNonNegFinite32(r.W),
		H: cleanNonNegFinite32(r.H),
	}
}

func intersectHostRect(a, b platform.Rect) platform.Rect {
	if a.Empty() || b.Empty() {
		return platform.Rect{}
	}
	x0 := max(a.X, b.X)
	y0 := max(a.Y, b.Y)
	x1 := min(a.X+a.W, b.X+b.W)
	y1 := min(a.Y+a.H, b.Y+b.H)
	if x1 <= x0 || y1 <= y0 {
		return platform.Rect{}
	}
	return platform.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func buildWireSpec(e *webHostEntry, windowVisible, focusReq bool) webHostWireSpec {
	rect := sanitizeHostRect(e.rect)
	clip := intersectHostRect(rect, sanitizeHostRect(e.clip))
	cutout := sanitizeHostRect(e.cutout)
	cutoutHidden := e.mode == platform.HostLive && !cutout.Empty() && !intersectHostRect(clip, cutout).Empty()
	visible := windowVisible &&
		!e.windowHidden &&
		e.mode == platform.HostLive &&
		!rect.Empty() &&
		!clip.Empty() &&
		!cutoutHidden
	return webHostWireSpec{
		id:           e.id,
		gen:          e.gen,
		x:            rect.X,
		y:            rect.Y,
		w:            rect.W,
		h:            rect.H,
		clipX:        clip.X,
		clipY:        clip.Y,
		clipW:        clip.W,
		clipH:        clip.H,
		order:        e.order,
		mode:         e.mode,
		visible:      visible,
		disabled:     e.disabled,
		cutoutHidden: cutoutHidden,
		focusReq:     focusReq && visible && !e.disabled,
	}
}

func sameWireState(a, b webHostWireSpec) bool {
	return a.id == b.id &&
		a.gen == b.gen &&
		a.x == b.x &&
		a.y == b.y &&
		a.w == b.w &&
		a.h == b.h &&
		a.clipX == b.clipX &&
		a.clipY == b.clipY &&
		a.clipW == b.clipW &&
		a.clipH == b.clipH &&
		a.order == b.order &&
		a.mode == b.mode &&
		a.visible == b.visible &&
		a.disabled == b.disabled &&
		a.cutoutHidden == b.cutoutHidden
}

func normalizeHostMode(mode platform.HostMode) platform.HostMode {
	switch mode {
	case platform.HostLive, platform.HostSnapshot, platform.HostHidden:
		return mode
	default:
		return platform.HostHidden
	}
}

func isValidHostID(id string) bool {
	return id != "" && len(id) <= MaxHostIDBytes && utf8.ValidString(id)
}

func (s *webHostState) updateExistingEntry(
	e *webHostEntry,
	spec platform.HostSpec,
	rejected bool,
	windowVisible bool,
	patch *webHostSyncPatch,
	rejectedEvents *[]rejectedHostEvent,
) {
	if e.rejected != rejected {
		if !e.rejected && e.hasWire {
			patch.removes = append(patch.removes, e.id)
		}
		gen, ok := s.allocGen()
		if !ok {
			return
		}
		*e = webHostEntry{id: spec.ID, gen: gen, rejected: rejected}
	}
	e.rect = spec.Rect
	e.clip = spec.Clip
	e.mode = normalizeHostMode(spec.Mode)
	e.order = spec.Order
	prevFocus := e.focus
	e.focus = spec.Focus
	e.disabled = spec.Disabled
	e.windowHidden = spec.WindowHidden
	e.cutout = spec.Cutout
	if e.rejected {
		if !e.rejectedSent {
			e.rejectedSent = true
			*rejectedEvents = append(*rejectedEvents, rejectedHostEvent{
				id:    e.id,
				event: platform.WebViewEvent{Kind: platform.WebViewEventLoad, Err: platform.ErrUnsupported},
			})
		}
		return
	}
	focusReq := e.focus && !prevFocus
	nextWire := buildWireSpec(e, windowVisible, focusReq)
	if !e.hasWire || !sameWireState(e.lastWire, nextWire) || nextWire.focusReq {
		e.lastWire = nextWire
		e.hasWire = true
		patch.upserts = append(patch.upserts, nextWire)
	}
}

func (s *webHostState) createEntry(
	spec platform.HostSpec,
	rejected bool,
	windowVisible bool,
	patch *webHostSyncPatch,
	rejectedEvents *[]rejectedHostEvent,
) *webHostEntry {
	gen, ok := s.allocGen()
	if !ok {
		return nil
	}
	e := &webHostEntry{
		id:           spec.ID,
		gen:          gen,
		rejected:     rejected,
		rect:         spec.Rect,
		clip:         spec.Clip,
		mode:         normalizeHostMode(spec.Mode),
		order:        spec.Order,
		focus:        spec.Focus,
		disabled:     spec.Disabled,
		windowHidden: spec.WindowHidden,
		cutout:       spec.Cutout,
	}
	if rejected {
		e.rejectedSent = true
		*rejectedEvents = append(*rejectedEvents, rejectedHostEvent{
			id:    e.id,
			event: platform.WebViewEvent{Kind: platform.WebViewEventLoad, Err: platform.ErrUnsupported},
		})
		return e
	}
	wire := buildWireSpec(e, windowVisible, e.focus)
	e.lastWire = wire
	e.hasWire = true
	patch.upserts = append(patch.upserts, wire)
	return e
}

func (s *webHostState) planSync(specs []platform.HostSpec, windowVisible bool) (webHostSyncPatch, bool, []rejectedHostEvent) {
	s.windowVisible = windowVisible
	s.hasWinVis = true
	if s.entries == nil && len(specs) == 0 {
		return webHostSyncPatch{}, false, nil
	}
	if s.entries == nil {
		s.entries = make(map[string]*webHostEntry, min(len(specs), MaxWebViewHosts))
	}

	seen := make(map[string]struct{}, min(len(specs), MaxWebViewHosts))
	var patch webHostSyncPatch
	var rejectedEvents []rejectedHostEvent

	for i := range specs {
		spec := specs[i]
		if spec.Kind != platform.HostWebView || !isValidHostID(spec.ID) {
			continue
		}
		if _, dup := seen[spec.ID]; dup {
			continue
		}
		rejected := validateWebViewConfig(spec.Config) != nil
		if e, exists := s.entries[spec.ID]; exists {
			seen[spec.ID] = struct{}{}
			s.updateExistingEntry(e, spec, rejected, windowVisible, &patch, &rejectedEvents)
			continue
		}
		if len(s.entries) >= MaxWebViewHosts {
			continue
		}
		e := s.createEntry(spec, rejected, windowVisible, &patch, &rejectedEvents)
		if e == nil {
			continue
		}
		seen[spec.ID] = struct{}{}
		s.entries[spec.ID] = e
	}

	for id, e := range s.entries {
		if _, keep := seen[id]; keep {
			continue
		}
		if !e.rejected && e.hasWire {
			patch.removes = append(patch.removes, id)
		}
		delete(s.entries, id)
	}
	if len(s.entries) == 0 {
		s.entries = nil
	}

	if len(patch.upserts) == 0 && len(patch.removes) == 0 {
		return webHostSyncPatch{}, false, rejectedEvents
	}
	seq, ok := s.allocSyncSeq()
	if !ok {
		return webHostSyncPatch{}, false, rejectedEvents
	}
	patch.syncSeq = seq
	return patch, true, rejectedEvents
}

func (s *webHostState) setWindowVisible(windowVisible bool) (webHostSyncPatch, bool) {
	if s.hasWinVis && s.windowVisible == windowVisible {
		return webHostSyncPatch{}, false
	}
	s.windowVisible = windowVisible
	s.hasWinVis = true
	if len(s.entries) == 0 {
		return webHostSyncPatch{}, false
	}
	var patch webHostSyncPatch
	for _, e := range s.entries {
		if e.rejected {
			continue
		}
		nextWire := buildWireSpec(e, windowVisible, false)
		if !e.hasWire || !sameWireState(e.lastWire, nextWire) {
			e.lastWire = nextWire
			e.hasWire = true
			patch.upserts = append(patch.upserts, nextWire)
		}
	}
	if len(patch.upserts) == 0 {
		return webHostSyncPatch{}, false
	}
	seq, ok := s.allocSyncSeq()
	if !ok {
		return webHostSyncPatch{}, false
	}
	patch.syncSeq = seq
	return patch, true
}

func (s *webHostState) takeClearAll() (webHostSyncPatch, bool) {
	if len(s.entries) == 0 {
		return webHostSyncPatch{}, false
	}
	hasLive := false
	for _, e := range s.entries {
		if !e.rejected && e.hasWire {
			hasLive = true
			break
		}
	}
	s.entries = nil
	if !hasLive {
		return webHostSyncPatch{}, false
	}
	seq, ok := s.allocSyncSeq()
	if !ok {
		return webHostSyncPatch{}, false
	}
	return webHostSyncPatch{syncSeq: seq, clearAll: true}, true
}

func (s *webHostState) resolveNavigateTarget(id string) (*webHostEntry, uint64, error) {
	e := s.entries[id]
	if e == nil {
		return nil, 0, errWebViewNotFound
	}
	if e.rejected {
		return nil, 0, platform.ErrUnsupported
	}
	return e, e.gen, nil
}

func (s *webHostState) commitNavigate(id string, expected *webHostEntry, gen uint64, urlStr, origin string) (webHostWireCmd, error) {
	cur := s.entries[id]
	if cur == nil || cur != expected || cur.gen != gen {
		return webHostWireCmd{}, platform.ErrCanceled
	}
	cur.lastURL = urlStr
	cur.expectedOrigin = origin
	return webHostWireCmd{
		hostID:       id,
		gen:          gen,
		cmd:          "navigate",
		url:          urlStr,
		targetOrigin: origin,
	}, nil
}

func (s *webHostState) planPostMessage(id, data string) (webHostWireCmd, error) {
	e := s.entries[id]
	if e == nil {
		return webHostWireCmd{}, errWebViewNotFound
	}
	if e.rejected {
		return webHostWireCmd{}, platform.ErrUnsupported
	}
	if !utf8.ValidString(data) {
		return webHostWireCmd{}, errWebViewMessageInvalid
	}
	if len(data) > MaxWebViewMessageBytes {
		return webHostWireCmd{}, errWebViewMessageTooLarge
	}
	if e.expectedOrigin == "" {
		return webHostWireCmd{}, errWebViewNoOrigin
	}
	return webHostWireCmd{
		hostID:       id,
		gen:          e.gen,
		cmd:          "postMessage",
		targetOrigin: e.expectedOrigin,
		data:         data,
	}, nil
}

func (s *webHostState) planClose(id string) (webHostWireCmd, bool) {
	e := s.entries[id]
	if e == nil {
		return webHostWireCmd{}, false
	}
	delete(s.entries, id)
	if len(s.entries) == 0 {
		s.entries = nil
	}
	if e.rejected || !e.hasWire {
		return webHostWireCmd{}, false
	}
	return webHostWireCmd{
		hostID: id,
		gen:    e.gen,
		cmd:    "close",
	}, true
}

func (s *webHostState) resolveInboundEvent(ev webHostWireEvent) (string, platform.WebViewEvent, bool) {
	if !isValidHostID(ev.hostID) || ev.gen == 0 || ev.gen > maxSafeJSInt {
		return "", platform.WebViewEvent{}, false
	}
	e := s.entries[ev.hostID]
	if e == nil || e.rejected || e.gen != ev.gen {
		return "", platform.WebViewEvent{}, false
	}
	switch ev.kind {
	case platform.WebViewEventLoad:
		if len(ev.url) > MaxWebViewURLBytes || !utf8.ValidString(ev.url) {
			return "", platform.WebViewEvent{}, false
		}
		return ev.hostID, platform.WebViewEvent{Kind: platform.WebViewEventLoad, URL: ev.url}, true
	case platform.WebViewEventMessage:
		if e.expectedOrigin == "" || ev.origin == "" || ev.origin == "null" || ev.origin != e.expectedOrigin {
			return "", platform.WebViewEvent{}, false
		}
		if len(ev.data) > MaxWebViewMessageBytes || !utf8.ValidString(ev.data) {
			return "", platform.WebViewEvent{}, false
		}
		return ev.hostID, platform.WebViewEvent{
			Kind:   platform.WebViewEventMessage,
			Data:   ev.data,
			Origin: ev.origin,
		}, true
	case platform.WebViewEventFocusIn:
		return ev.hostID, platform.WebViewEvent{Kind: platform.WebViewEventFocusIn}, true
	case platform.WebViewEventFocusOut:
		if ev.delta < -1 || ev.delta > 1 {
			return "", platform.WebViewEvent{}, false
		}
		return ev.hostID, platform.WebViewEvent{Kind: platform.WebViewEventFocusOut, Delta: ev.delta}, true
	default:
		return "", platform.WebViewEvent{}, false
	}
}
