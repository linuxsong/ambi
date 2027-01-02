package web

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	// maxOpenURLBytes aligns with worker.mjs MAX_HOST_URL_BYTES.
	maxOpenURLBytes   = MaxWebViewURLBytes
	maxPendingOpenURL = 64

	// Shared OpenURL protocol error codes mirrored in js/host.mjs and js/worker.mjs.
	OpenURLErrNone        uint8 = 0
	OpenURLErrAborted     uint8 = 1 // Cancel/Escape/cancelOpenURL/pagehide(persisted) -> ErrCanceled
	OpenURLErrUnavailable uint8 = 2 // platform.ErrUnavailable
	OpenURLErrInvalid     uint8 = 3 // rejected by host URL allowlist
	OpenURLErrUnsupported uint8 = 4 // platform.ErrUnsupported
)

var (
	errOpenURLInvalidUTF8   = errors.New("platform/web: OpenURL requires valid UTF-8 URL")
	errOpenURLTooLong       = errors.New("platform/web: OpenURL exceeds 8192-byte limit")
	errOpenURLControlChar   = errors.New("platform/web: OpenURL rejects control characters")
	errOpenURLInvalidHost   = errors.New("platform/web: OpenURL requires a valid non-empty host")
	errOpenURLInvalidTarget = errors.New("platform/web: OpenURL requires a non-empty target")
	errOpenURLRejected      = errors.New("platform/web: OpenURL rejected by host")
)

func hasUnicodeControlRune(s string) bool {
	for _, r := range s {
		if r >= 0x7f && r <= 0x9f {
			return true
		}
	}
	return false
}

func isValidOpenURLPort(port string) bool {
	if port == "" || len(port) > 5 || port[0] == '0' {
		return false
	}
	n := 0
	for i := range len(port) {
		c := port[i]
		if c < '0' || c > '9' {
			return false
		}
		n = n*10 + int(c-'0')
	}
	return n >= 1 && n <= 65535
}

func isValidOpenURLHostName(host string) bool {
	if host == "" || host == "." || host == ".." || hasUnicodeControlRune(host) {
		return false
	}
	for i := range len(host) {
		if host[i] < 0x20 || host[i] == 0x7f {
			return false
		}
	}
	return !strings.ContainsAny(host, " \t\r\n%\\[]<>\"{}|^/?#@")
}

func isValidOpenURLHost(host string) bool {
	if host == "" {
		return false
	}
	if host[0] == '[' {
		closeIdx := strings.IndexByte(host, ']')
		if closeIdx <= 1 {
			return false
		}
		inner := host[1:closeIdx]
		tail := host[closeIdx+1:]
		if tail != "" && (tail[0] != ':' || !isValidOpenURLPort(tail[1:])) {
			return false
		}
		if strings.ContainsRune(inner, '%') {
			return false
		}
		addr, err := netip.ParseAddr(inner)
		return err == nil && addr.Is6()
	}
	name := host
	if h, p, hasColon := strings.Cut(host, ":"); hasColon {
		if strings.IndexByte(p, ':') >= 0 || !isValidOpenURLPort(p) {
			return false
		}
		name = h
	}
	return isValidOpenURLHostName(name)
}

func validateHTTPWebOpenURL(rawURL string, u *url.URL) error {
	rest := rawURL[len(u.Scheme)+1:]
	if u.Opaque != "" || !strings.HasPrefix(rest, "//") {
		return errOpenURLInvalidHost
	}
	afterSlashes := rest[2:]
	authEnd := strings.IndexAny(afterSlashes, "/?#")
	authority := afterSlashes
	if authEnd >= 0 {
		authority = afterSlashes[:authEnd]
	}
	if authority == "" || strings.ContainsRune(authority, '\\') {
		return errOpenURLInvalidHost
	}
	if !isValidOpenURLHost(u.Host) {
		return errOpenURLInvalidHost
	}
	return nil
}

func validateOpaqueWebOpenURL(rawURL string, u *url.URL) error {
	rest := rawURL[len(u.Scheme)+1:]
	if strings.HasPrefix(rest, "/") || u.Path != "" || strings.TrimSpace(u.Opaque) == "" {
		return errOpenURLInvalidTarget
	}
	return nil
}

// validateWebOpenURL checks rawURL against platform.ValidateExternalURL, UTF-8
// well-formedness, the 8192-byte wire limit, and the Web scheme allowlist
// (http, https, mailto, tel). Dangerous schemes return explicit rejection
// errors; other syntactically valid custom schemes wrap platform.ErrUnsupported.
func validateWebOpenURL(rawURL string) error {
	if err := platform.ValidateExternalURL(rawURL); err != nil {
		return err
	}
	if !utf8.ValidString(rawURL) {
		return errOpenURLInvalidUTF8
	}
	if len(rawURL) > maxOpenURLBytes {
		return errOpenURLTooLong
	}
	if hasUnicodeControlRune(rawURL) {
		return errOpenURLControlChar
	}
	// ValidateExternalURL already verified url.Parse succeeds with a valid scheme.
	u, _ := url.Parse(rawURL)
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https":
		return validateHTTPWebOpenURL(rawURL, u)
	case "mailto", "tel":
		return validateOpaqueWebOpenURL(rawURL, u)
	case "javascript", "data", "blob", "about", "vbscript", "filesystem":
		return fmt.Errorf("platform/web: OpenURL rejects %s: URLs", scheme)
	default:
		return fmt.Errorf("platform/web: OpenURL scheme %q: %w", scheme, platform.ErrUnsupported)
	}
}

func openURLErrorFromCode(code uint8) error {
	switch code {
	case OpenURLErrNone:
		return nil
	case OpenURLErrAborted:
		return platform.ErrCanceled
	case OpenURLErrUnavailable:
		return platform.ErrUnavailable
	case OpenURLErrInvalid:
		return errOpenURLRejected
	case OpenURLErrUnsupported:
		return platform.ErrUnsupported
	default:
		return platform.ErrUnavailable
	}
}

type pendingOpenURL struct {
	reqID      uint64
	handle     *platform.OutboundHandle
	stopCancel func() bool
}

func (e *pendingOpenURL) stop() {
	if e != nil && e.stopCancel != nil {
		e.stopCancel()
		e.stopCancel = nil
	}
}

// webOpenURLState owns Worker-side pending OpenURL request IDs, cancel hooks,
// and BFCache suspension/epoch gating. Its mutex is a pure leaf lock: callers
// stop cancellation hooks and settle OutboundHandles outside mu.
type webOpenURLState struct {
	mu        sync.Mutex
	nextReqID uint64
	epoch     uint32
	suspended bool
	pending   map[uint64]*pendingOpenURL
}

func (s *webOpenURLState) allocate(handle *platform.OutboundHandle) (uint64, uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.suspended {
		return 0, 0, platform.ErrCanceled
	}
	if len(s.pending) >= maxPendingOpenURL {
		return 0, 0, fmt.Errorf("platform/web: OpenURL pending limit (%d) exceeded: %w", maxPendingOpenURL, platform.ErrUnavailable)
	}
	if s.nextReqID >= maxSafeJSInt {
		return 0, 0, fmt.Errorf("platform/web: OpenURL request ID exhausted: %w", platform.ErrUnavailable)
	}
	s.nextReqID++
	reqID := s.nextReqID
	if s.pending == nil {
		s.pending = make(map[uint64]*pendingOpenURL)
	}
	s.pending[reqID] = &pendingOpenURL{
		reqID:  reqID,
		handle: handle,
	}
	return reqID, s.epoch, nil
}

func (s *webOpenURLState) has(reqID uint64) bool {
	s.mu.Lock()
	_, ok := s.pending[reqID]
	s.mu.Unlock()
	return ok
}

func (s *webOpenURLState) bindCancel(reqID uint64, stop func() bool) bool {
	s.mu.Lock()
	entry := s.pending[reqID]
	if entry == nil {
		s.mu.Unlock()
		if stop != nil {
			stop()
		}
		return false
	}
	entry.stopCancel = stop
	s.mu.Unlock()
	return true
}

func (s *webOpenURLState) take(reqID uint64) (*pendingOpenURL, bool) {
	s.mu.Lock()
	entry, ok := s.pending[reqID]
	if ok {
		delete(s.pending, reqID)
	}
	s.mu.Unlock()
	return entry, ok
}

func (s *webOpenURLState) takeAllLocked() []*pendingOpenURL {
	if len(s.pending) == 0 {
		s.pending = nil
		return nil
	}
	entries := make([]*pendingOpenURL, 0, len(s.pending))
	for _, e := range s.pending {
		entries = append(entries, e)
	}
	s.pending = nil
	slices.SortFunc(entries, func(a, b *pendingOpenURL) int {
		return cmp.Compare(a.reqID, b.reqID)
	})
	return entries
}

// setSuspended updates the BFCache suspension state and monotonic recovery
// epoch. Entering suspend detaches and returns all currently pending entries in
// FIFO reqID order so the caller settles them with ErrCanceled outside mu
// without advancing OutboundBarrier.
func (s *webOpenURLState) setSuspended(suspended bool, epoch uint32) []*pendingOpenURL {
	s.mu.Lock()
	s.suspended = suspended
	if epoch > s.epoch {
		s.epoch = epoch
	}
	var detached []*pendingOpenURL
	if suspended {
		detached = s.takeAllLocked()
	}
	s.mu.Unlock()
	return detached
}

// clearForTeardown stops all registered cancellation hooks and empties pending
// without settling OutboundHandles, leaving final delivery to OutboundBarrier
// DrainOnShutdown or Abort.
func (s *webOpenURLState) clearForTeardown() {
	s.mu.Lock()
	entries := s.takeAllLocked()
	s.mu.Unlock()
	for _, e := range entries {
		e.stop()
	}
}

func (s *webOpenURLState) pendingCount() int {
	s.mu.Lock()
	n := len(s.pending)
	s.mu.Unlock()
	return n
}
