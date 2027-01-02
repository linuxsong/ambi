package web

import (
	"errors"
	"net/netip"
	"net/url"
	"strconv"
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
	focus        bool
}

type webHostSyncPatch struct {
	syncSeq       uint64
	clearAll      bool
	windowVisible bool
	recoveryEpoch uint32
	upserts       []webHostWireSpec
	removes       []string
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
	gen   uint64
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
	recoveryEpoch uint32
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

func isASCIIHex(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isLDHChar(b byte) bool {
	return isASCIIDigit(b) || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '-'
}

func hasInvalidURLBytes(s string) bool {
	for i := range len(s) {
		b := s[i]
		if b <= 0x20 || b == 0x7f || b == '\\' {
			return true
		}
		if b != '%' {
			continue
		}
		if i+2 >= len(s) || !isASCIIHex(s[i+1]) || !isASCIIHex(s[i+2]) {
			return true
		}
	}
	return false
}

func hasASCIIControlOrSpace(s string) bool {
	for i := range len(s) {
		if s[i] <= 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func isAllowedWebScheme(scheme string) bool {
	return scheme == "http" || scheme == "https"
}

func splitSchemeAndAuthority(raw string) (scheme, authority string, ok bool) {
	sep := strings.Index(raw, "://")
	if sep <= 0 {
		return "", "", false
	}
	scheme = strings.ToLower(raw[:sep])
	if !isAllowedWebScheme(scheme) {
		return "", "", false
	}
	rest := raw[sep+3:]
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		authority = rest
	} else {
		authority = rest[:end]
	}
	if authority == "" {
		return "", "", false
	}
	for i := range len(authority) {
		b := authority[i]
		if b < 0x21 || b > 0x7e || b == '@' || b == '%' || b == '\\' {
			return "", "", false
		}
	}
	return scheme, authority, true
}

func isStrictPort(port string) bool {
	if port == "" || len(port) > 5 || port[0] == '0' {
		return false
	}
	for i := range len(port) {
		if !isASCIIDigit(port[i]) {
			return false
		}
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

func isNumericLastLabel(label string) bool {
	if len(label) >= 2 && label[0] == '0' && (label[1] == 'x' || label[1] == 'X') {
		for i := 2; i < len(label); i++ {
			if !isASCIIHex(label[i]) {
				return false
			}
		}
		return true
	}
	for i := range len(label) {
		if !isASCIIDigit(label[i]) {
			return false
		}
	}
	return true
}

func isValidLDHHost(host string) bool {
	if host == "" || len(host) > 253 || host[0] == '.' || host[len(host)-1] == '.' {
		return false
	}
	labels := strings.Split(host, ".")
	for i, lbl := range labels {
		if lbl == "" || len(lbl) > 63 || lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return false
		}
		for j := range len(lbl) {
			if !isLDHChar(lbl[j]) {
				return false
			}
		}
		if len(lbl) >= 4 && strings.EqualFold(lbl[:4], "xn--") {
			return false
		}
		if i == len(labels)-1 && isNumericLastLabel(lbl) {
			return false
		}
	}
	return true
}

func parseIPv6Authority(authority string) (canonHost, port string, ok bool) {
	closeIdx := strings.IndexByte(authority, ']')
	if closeIdx <= 1 {
		return "", "", false
	}
	inner := authority[1:closeIdx]
	tail := authority[closeIdx+1:]
	if tail != "" {
		if tail[0] != ':' {
			return "", "", false
		}
		port = tail[1:]
		if !isStrictPort(port) {
			return "", "", false
		}
	}
	if strings.ContainsRune(inner, '%') || !strings.ContainsRune(inner, ':') {
		return "", "", false
	}
	addr, err := netip.ParseAddr(inner)
	if err != nil || !addr.Is6() || addr.Is4In6() || addr.String() != inner {
		return "", "", false
	}
	return "[" + inner + "]", port, true
}

func parseHostPortAuthority(authority string) (canonHost, port string, ok bool) {
	if authority[0] == '[' {
		return parseIPv6Authority(authority)
	}
	rawHost := authority
	if h, p, hasColon := strings.Cut(authority, ":"); hasColon {
		rawHost = h
		port = p
		if strings.IndexByte(port, ':') >= 0 || !isStrictPort(port) {
			return "", "", false
		}
	}
	if rawHost == "" {
		return "", "", false
	}
	if addr, err := netip.ParseAddr(rawHost); err == nil {
		if !addr.Is4() || addr.String() != rawHost {
			return "", "", false
		}
		return rawHost, port, true
	}
	if !isValidLDHHost(rawHost) {
		return "", "", false
	}
	return strings.ToLower(rawHost), port, true
}

func canonicalWebOrigin(scheme, canonHost, port string) string {
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port == "" {
		return scheme + "://" + canonHost
	}
	return scheme + "://" + canonHost + ":" + port
}

func parseWebViewURL(raw string) (string, string, error) {
	if raw == "" || len(raw) > MaxWebViewURLBytes || !utf8.ValidString(raw) || hasInvalidURLBytes(raw) {
		return "", "", errWebViewInvalidURL
	}
	scheme, authority, ok := splitSchemeAndAuthority(raw)
	if !ok {
		return "", "", errWebViewInvalidURL
	}
	canonHost, port, ok := parseHostPortAuthority(authority)
	if !ok {
		return "", "", errWebViewInvalidURL
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, scheme) || u.Host != authority || u.User != nil {
		return "", "", errWebViewInvalidURL
	}
	return raw, canonicalWebOrigin(scheme, canonHost, port), nil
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

func buildWireSpec(e *webHostEntry) webHostWireSpec {
	rect := sanitizeHostRect(e.rect)
	clip := intersectHostRect(rect, sanitizeHostRect(e.clip))
	cutout := sanitizeHostRect(e.cutout)
	cutoutHidden := e.mode == platform.HostLive && !cutout.Empty() && !intersectHostRect(clip, cutout).Empty()
	// Spec visibility reflects only host-level state; window/document visibility
	// travels out-of-band on webHostSyncPatch.windowVisible.
	visible := !e.windowHidden &&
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
		focus:        e.focus,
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
		a.cutoutHidden == b.cutoutHidden &&
		a.focus == b.focus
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
	patch *webHostSyncPatch,
	rejectedEvents *[]rejectedHostEvent,
) {
	if e.rejected != rejected {
		gen, ok := s.allocGen()
		if !ok {
			return
		}
		if !e.rejected && e.hasWire {
			patch.removes = append(patch.removes, e.id)
		}
		*e = webHostEntry{id: spec.ID, gen: gen, rejected: rejected}
	}
	e.rect = spec.Rect
	e.clip = spec.Clip
	e.mode = normalizeHostMode(spec.Mode)
	e.order = spec.Order
	e.focus = spec.Focus
	e.disabled = spec.Disabled
	e.windowHidden = spec.WindowHidden
	e.cutout = spec.Cutout
	if e.rejected {
		if !e.rejectedSent {
			e.rejectedSent = true
			*rejectedEvents = append(*rejectedEvents, rejectedHostEvent{
				id:    e.id,
				gen:   e.gen,
				event: platform.WebViewEvent{Kind: platform.WebViewEventLoad, Err: platform.ErrUnsupported},
			})
		}
		return
	}
	nextWire := buildWireSpec(e)
	if !e.hasWire || !sameWireState(e.lastWire, nextWire) {
		e.lastWire = nextWire
		e.hasWire = true
		patch.upserts = append(patch.upserts, nextWire)
	}
}

func (s *webHostState) createEntry(
	spec platform.HostSpec,
	rejected bool,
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
			gen:   e.gen,
			event: platform.WebViewEvent{Kind: platform.WebViewEventLoad, Err: platform.ErrUnsupported},
		})
		return e
	}
	wire := buildWireSpec(e)
	e.lastWire = wire
	e.hasWire = true
	patch.upserts = append(patch.upserts, wire)
	return e
}

func (s *webHostState) hasLiveWire() bool {
	for _, e := range s.entries {
		if !e.rejected && e.hasWire {
			return true
		}
	}
	return false
}

func (s *webHostState) planSync(specs []platform.HostSpec, windowVisible bool, recoveryEpoch uint32) (webHostSyncPatch, bool, []rejectedHostEvent) {
	winVisChanged := !s.hasWinVis || s.windowVisible != windowVisible || s.recoveryEpoch != recoveryEpoch
	s.windowVisible = windowVisible
	s.hasWinVis = true
	s.recoveryEpoch = recoveryEpoch
	if s.entries == nil && len(specs) == 0 {
		return webHostSyncPatch{}, false, nil
	}
	if s.entries == nil {
		s.entries = make(map[string]*webHostEntry, min(len(specs), MaxWebViewHosts))
	}

	seen := make(map[string]struct{}, min(len(specs), MaxWebViewHosts))
	var ordered []platform.HostSpec
	for i := range specs {
		spec := specs[i]
		if spec.Kind != platform.HostWebView || !isValidHostID(spec.ID) {
			continue
		}
		if _, dup := seen[spec.ID]; dup {
			continue
		}
		seen[spec.ID] = struct{}{}
		ordered = append(ordered, spec)
		if len(ordered) >= MaxWebViewHosts {
			break
		}
	}

	patch := webHostSyncPatch{
		windowVisible: windowVisible,
		recoveryEpoch: recoveryEpoch,
	}
	var rejectedEvents []rejectedHostEvent

	// Remove retired hosts before adding new ones so full-capacity replacements succeed.
	for id, e := range s.entries {
		if _, keep := seen[id]; keep {
			continue
		}
		if !e.rejected && e.hasWire {
			patch.removes = append(patch.removes, id)
		}
		delete(s.entries, id)
	}

	for i := range ordered {
		spec := ordered[i]
		rejected := validateWebViewConfig(spec.Config) != nil
		if e, exists := s.entries[spec.ID]; exists {
			s.updateExistingEntry(e, spec, rejected, &patch, &rejectedEvents)
			continue
		}
		if len(s.entries) >= MaxWebViewHosts {
			continue
		}
		e := s.createEntry(spec, rejected, &patch, &rejectedEvents)
		if e == nil {
			continue
		}
		s.entries[spec.ID] = e
	}
	if len(s.entries) == 0 {
		s.entries = nil
	}

	if len(patch.upserts) == 0 && len(patch.removes) == 0 && !(winVisChanged && s.hasLiveWire()) {
		return webHostSyncPatch{}, false, rejectedEvents
	}
	seq, ok := s.allocSyncSeq()
	if !ok {
		return webHostSyncPatch{}, false, rejectedEvents
	}
	patch.syncSeq = seq
	return patch, true, rejectedEvents
}

func (s *webHostState) setWindowVisible(windowVisible bool, recoveryEpoch uint32) (webHostSyncPatch, bool) {
	if s.hasWinVis && s.windowVisible == windowVisible && s.recoveryEpoch == recoveryEpoch {
		return webHostSyncPatch{}, false
	}
	s.windowVisible = windowVisible
	s.hasWinVis = true
	s.recoveryEpoch = recoveryEpoch
	if !s.hasLiveWire() {
		return webHostSyncPatch{}, false
	}
	seq, ok := s.allocSyncSeq()
	if !ok {
		return webHostSyncPatch{}, false
	}
	return webHostSyncPatch{
		syncSeq:       seq,
		windowVisible: windowVisible,
		recoveryEpoch: recoveryEpoch,
	}, true
}

func (s *webHostState) takeClearAll(recoveryEpoch uint32) (webHostSyncPatch, bool) {
	s.recoveryEpoch = recoveryEpoch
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
	return webHostSyncPatch{
		syncSeq:       seq,
		clearAll:      true,
		windowVisible: s.windowVisible,
		recoveryEpoch: recoveryEpoch,
	}, true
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
	if len(data) > MaxWebViewMessageBytes {
		return webHostWireCmd{}, errWebViewMessageTooLarge
	}
	if !utf8.ValidString(data) {
		return webHostWireCmd{}, errWebViewMessageInvalid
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
		// D4-b (v1 policy A): cross-origin loads cannot expose contentWindow.location.href
		// under SOP, so the host falls back to the last validated navigate URL. Treat URL as
		// informational/non-empty only and never use it for security or origin attribution.
		if ev.url == "" || len(ev.url) > MaxWebViewURLBytes || !utf8.ValidString(ev.url) || hasASCIIControlOrSpace(ev.url) {
			return "", platform.WebViewEvent{}, false
		}
		if len(ev.url) >= 6 && strings.EqualFold(ev.url[:6], "about:") {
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
