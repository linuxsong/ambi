package netimage

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/core"
)

const (
	maxRedirects = 10
	respDrainCap = 2 << 10
)

var (
	defaultLoaderOnce sync.Once
	defaultLoader     *Loader
)

// Default returns the process-wide lazily initialized Loader configured with
// zero-value Options. Package netimage registers no init() functions; the
// default loader is created on first call.
func Default() *Loader {
	defaultLoaderOnce.Do(func() {
		defaultLoader = New(Options{})
	})
	return defaultLoader
}

// Loader fetches, safely decodes, and caches remote images with fair
// concurrency scheduling and 64 MiB decode-queue encoded-byte backpressure.
// All exported methods are safe for concurrent use.
type Loader struct {
	cfg            normalizedOptions
	now            func() time.Time
	transport      http.RoundTripper
	ownedTransport *http.Transport

	closed     atomic.Bool
	lifeCtx    context.Context
	lifeCancel context.CancelFunc

	flightMu sync.Mutex
	flights  map[decodedCacheKey]*inflightCall

	cacheMu   sync.Mutex
	cacheGen  uint64
	decoded   decodedCache
	encoded   encodedCache
	repStates map[encodedCacheKey]*repEpochState

	netSched    *slotScheduler
	decodeSched *slotScheduler
}

type inflightCall struct {
	gen          uint64
	dKey         decodedCacheKey
	eKey         encodedCacheKey
	initialURL   *url.URL
	repState     *repEpochState
	repEpoch     uint64
	fromL1b      bool
	l1bData      []byte
	l1bExpiresAt time.Time

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	waiters  int
	finished bool
	detached atomic.Bool

	canonical *core.ImageData
	err       error
}

type flightResult struct {
	canonical *core.ImageData
	encoded   []byte
	policy    cachePolicy
	err       error
}

// New creates an independent Loader configured with options.
func New(options Options) *Loader {
	cfg := normalizeOptions(options)
	tr := options.Transport
	var owned *http.Transport
	if tr == nil {
		owned = newDefaultTransport(cfg)
		tr = owned
	}
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	return &Loader{
		cfg:            cfg,
		now:            time.Now,
		transport:      tr,
		ownedTransport: owned,
		lifeCtx:        lifeCtx,
		lifeCancel:     lifeCancel,
		flights:        make(map[decodedCacheKey]*inflightCall),
		decoded:        newDecodedCache(cfg.decodedCacheBytes),
		encoded:        newEncodedCache(cfg.encodedCacheBytes),
		repStates:      make(map[encodedCacheKey]*repEpochState),
		netSched:       newSlotScheduler(cfg.maxConcurrent, cfg.maxConcurrentPerHost),
		decodeSched:    newSlotScheduler(cfg.maxConcurrentDecode, 0),
	}
}

// Load fetches and decodes rawURL with optional LoadOptions using the default
// process-wide Loader.
func Load(ctx context.Context, rawURL string, opts ...LoadOption) (*core.ImageData, error) {
	return Default().Load(ctx, rawURL, opts...)
}

// Load fetches and decodes rawURL with optional LoadOptions, returning an
// isolated immutable *core.ImageData handle.
func (l *Loader) Load(ctx context.Context, rawURL string, opts ...LoadOption) (*core.ImageData, error) {
	req := Request{URL: rawURL}
	for _, opt := range opts {
		if opt != nil {
			opt(&req)
		}
	}
	return l.LoadRequest(ctx, req)
}

// LoadRequest fetches and decodes req, returning an isolated immutable
// *core.ImageData handle.
func (l *Loader) LoadRequest(ctx context.Context, req Request) (*core.ImageData, error) {
	if l == nil {
		return nil, fmt.Errorf("netimage: nil loader: %w", fs.ErrInvalid)
	}
	if l.closed.Load() {
		return nil, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parsedURL, canonicalURL, err := canonicalizeURL(req.URL)
	if err != nil {
		return nil, err
	}
	if err := checkTransportHostPolicy(l.cfg.hostPolicy, l.ownedTransport != nil, defaultTransportSupportsPublicHostPolicy); err != nil {
		return nil, err
	}
	if err := validateURLHostPolicy(parsedURL, l.cfg.hostPolicy); err != nil {
		return nil, err
	}

	eKey := encodedCacheKey{canonicalURL: canonicalURL, version: req.Version}
	dKey := decodedCacheKey{encoded: eKey, ignoreOrientation: req.IgnoreOrientation}

	hitImg, flight, err := l.joinOrStartFlight(dKey, parsedURL)
	if err != nil {
		return nil, err
	}
	if hitImg != nil {
		return hitImg, nil
	}

	select {
	case <-flight.done:
		if l.closed.Load() {
			return nil, ErrClosed
		}
		return cloneImageDataHandle(flight.canonical), flight.err
	case <-l.lifeCtx.Done():
		l.detachFlightWaiter(flight)
		return nil, ErrClosed
	case <-ctx.Done():
		l.detachFlightWaiter(flight)
		if l.closed.Load() {
			return nil, ErrClosed
		}
		return nil, ctx.Err()
	}
}

// ClearCache removes all cached decoded and encoded entries and advances the
// cache generation so in-flight loads started earlier cannot populate or evict
// newer cache entries.
func (l *Loader) ClearCache() {
	if l == nil {
		return
	}
	l.flightMu.Lock()
	clear(l.flights)
	l.cacheMu.Lock()
	l.cacheGen++
	l.decoded.clear()
	l.encoded.clear()
	clear(l.repStates)
	l.cacheMu.Unlock()
	l.flightMu.Unlock()
}

// Close permanently shuts down the Loader, cancels all in-flight operations,
// clears in-memory caches, and closes idle connections on an internally created
// transport. Close is idempotent and safe on nil receivers. A caller-supplied
// Options.Transport is never closed or modified.
func (l *Loader) Close() {
	if l == nil {
		return
	}
	l.flightMu.Lock()
	if l.closed.Swap(true) {
		l.flightMu.Unlock()
		return
	}
	l.lifeCancel()
	clear(l.flights)
	l.cacheMu.Lock()
	l.cacheGen++
	l.decoded.clear()
	l.encoded.clear()
	clear(l.repStates)
	l.cacheMu.Unlock()
	l.flightMu.Unlock()

	l.netSched.closeAll()
	l.decodeSched.closeAll()
	if l.ownedTransport != nil {
		l.ownedTransport.CloseIdleConnections()
	}
}

func (l *Loader) clockNow() time.Time {
	return l.now()
}

func (l *Loader) joinOrStartFlight(dKey decodedCacheKey, parsedURL *url.URL) (*core.ImageData, *inflightCall, error) {
	l.flightMu.Lock()
	if l.closed.Load() {
		l.flightMu.Unlock()
		return nil, nil, ErrClosed
	}
	if existing, ok := l.flights[dKey]; ok {
		existing.waiters++
		l.flightMu.Unlock()
		return nil, existing, nil
	}

	l.cacheMu.Lock()
	now := l.clockNow()
	if canonical, hit, expired := l.decoded.get(dKey, now); hit {
		l.cacheMu.Unlock()
		l.flightMu.Unlock()
		return cloneImageDataHandle(canonical), nil, nil
	} else if expired {
		l.gcRepStateLocked(dKey.encoded)
	}

	f := l.createFlightLocked(dKey, parsedURL, now)
	l.flights[dKey] = f
	l.cacheMu.Unlock()
	l.flightMu.Unlock()

	go l.runFlight(f)
	return nil, f, nil
}

// Caller holds l.flightMu and l.cacheMu.
func (l *Loader) createFlightLocked(dKey decodedCacheKey, parsedURL *url.URL, now time.Time) *inflightCall {
	eKey := dKey.encoded
	fCtx, fCancel := context.WithCancel(l.lifeCtx)
	f := &inflightCall{
		gen:        l.cacheGen,
		dKey:       dKey,
		eKey:       eKey,
		initialURL: parsedURL,
		ctx:        fCtx,
		cancel:     fCancel,
		done:       make(chan struct{}),
		waiters:    1,
	}

	if st := l.repStates[eKey]; st != nil {
		if data, exp, hit, removed := l.encoded.get(eKey, st.epoch, now); hit {
			st.activeCount++
			f.fromL1b = true
			f.repState = st
			f.repEpoch = st.epoch
			f.l1bData = data
			f.l1bExpiresAt = exp
			return f
		} else if removed {
			l.gcRepStateLocked(eKey)
		}
	}

	st := l.ensureRepStateLocked(eKey)
	st.epoch++
	st.activeCount++
	f.repState = st
	f.repEpoch = st.epoch
	return f
}

// Caller holds l.cacheMu.
func (l *Loader) ensureRepStateLocked(eKey encodedCacheKey) *repEpochState {
	if st, ok := l.repStates[eKey]; ok {
		return st
	}
	st := &repEpochState{}
	l.repStates[eKey] = st
	return st
}

// Caller holds l.flightMu.
func (l *Loader) deleteFlightIfCurrentLocked(f *inflightCall) {
	if l.flights[f.dKey] == f {
		delete(l.flights, f.dKey)
	}
}

// Caller holds l.flightMu. Acquires l.cacheMu in flightMu -> cacheMu order.
func (l *Loader) invalidateRepFlightLocked(f *inflightCall) {
	if f.fromL1b || f.repState == nil {
		return
	}
	l.cacheMu.Lock()
	if l.repStates[f.eKey] == f.repState && f.repState.epoch == f.repEpoch {
		f.repState.epoch++
	}
	l.cacheMu.Unlock()
}

func (l *Loader) detachFlightWaiter(f *inflightCall) {
	var cancel context.CancelFunc
	l.flightMu.Lock()
	if f.waiters > 0 {
		f.waiters--
	}
	if f.waiters == 0 && !f.finished {
		f.detached.Store(true)
		l.deleteFlightIfCurrentLocked(f)
		l.invalidateRepFlightLocked(f)
		cancel = f.cancel
	}
	l.flightMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (l *Loader) runFlight(f *inflightCall) {
	defer f.cancel()
	var res flightResult
	if f.fromL1b {
		res = l.runFromL1bFlight(f)
	} else {
		res = l.runNetworkFlight(f)
	}
	l.commitAndFinishFlight(f, res)
}

func (l *Loader) runFromL1bFlight(f *inflightCall) flightResult {
	if err := l.decodeSched.acquireAfter(f.ctx, 0, nil); err != nil {
		return flightResult{err: err}
	}
	defer l.decodeSched.release("")

	rgba, err := decodeImageBytes(f.ctx, f.l1bData, f.dKey.ignoreOrientation)
	if err != nil {
		return flightResult{err: err}
	}
	return flightResult{
		canonical: buildImageData(rgba),
		policy: cachePolicy{
			admission: cacheAdmitFresh,
			expiresAt: f.l1bExpiresAt,
		},
	}
}

func (l *Loader) runNetworkFlight(f *inflightCall) flightResult {
	origin := urlOrigin(f.initialURL)
	lease, err := acquireNetWithBackpressure(f.ctx, origin, l.netSched, l.decodeSched)
	if err != nil {
		return flightResult{err: err}
	}
	defer lease.ReleaseOnce()

	rawEncoded, policy, err := l.fetchEncodedPayload(f.ctx, f.initialURL)
	if err != nil {
		return flightResult{err: err}
	}

	if err := l.decodeSched.acquireAfter(f.ctx, int64(len(rawEncoded)), lease.ReleaseOnce); err != nil {
		return flightResult{err: err}
	}
	defer l.decodeSched.release("")

	rgba, err := decodeImageBytes(f.ctx, rawEncoded, f.dKey.ignoreOrientation)
	if err != nil {
		return flightResult{err: err}
	}

	// Compact off-lock before entering commitAndFinishFlight so cacheMu never
	// performs large copies and encodedCache.put strictly enforces len == cap.
	var compacted []byte
	if l.shouldCompactForL1b(policy, rawEncoded) {
		compacted = compactBytes(rawEncoded)
	}
	return flightResult{
		canonical: buildImageData(rgba),
		encoded:   compacted,
		policy:    policy,
	}
}

func (l *Loader) shouldCompactForL1b(policy cachePolicy, rawEncoded []byte) bool {
	return policy.admission == cacheAdmitFresh &&
		l.cfg.encodedCacheBytes > 0 &&
		len(rawEncoded) > 0 &&
		len(rawEncoded) <= l.cfg.encodedCacheBytes
}

func (l *Loader) fetchEncodedPayload(parentCtx context.Context, initialURL *url.URL) ([]byte, cachePolicy, error) {
	reqCtx, reqCancel := context.WithTimeout(parentCtx, l.cfg.timeout)
	resp, hopReqTime, hopRespTime, followedRedirect, err := l.doGetWithRedirects(reqCtx, initialURL)
	if err != nil {
		classified := classifyHTTPError(parentCtx, reqCtx, err)
		reqCancel()
		return nil, cachePolicy{}, classified
	}
	if resp.StatusCode != http.StatusOK {
		closeRespBody(resp, true)
		reqCancel()
		return nil, cachePolicy{}, newHTTPError(resp.StatusCode)
	}
	rawEncoded, readErr := readBoundedImageStream(reqCtx, resp.Body, resp.ContentLength)
	closeRespBody(resp, false)
	if readErr != nil {
		classified := classifyHTTPError(parentCtx, reqCtx, readErr)
		reqCancel()
		return nil, cachePolicy{}, classified
	}
	reqCancel()
	if followedRedirect {
		return rawEncoded, cachePolicy{admission: cacheAdmitStaleImmediately}, nil
	}
	return rawEncoded, parseCachePolicy(resp.Header, hopReqTime, hopRespTime), nil
}

func (l *Loader) commitAndFinishFlight(f *inflightCall, res flightResult) {
	l.flightMu.Lock()
	closed := l.closed.Load()
	if closed {
		f.canonical = nil
		f.err = ErrClosed
	} else {
		f.canonical = res.canonical
		f.err = res.err
	}
	f.finished = true
	l.deleteFlightIfCurrentLocked(f)

	l.cacheMu.Lock()
	if !closed && l.canMutateCacheLocked(f) {
		l.applyCacheOutcomeLocked(f, res)
	}
	l.releaseRepFlightLocked(f)
	l.cacheMu.Unlock()
	l.flightMu.Unlock()

	close(f.done)
}

// Caller holds l.cacheMu.
func (l *Loader) canMutateCacheLocked(f *inflightCall) bool {
	if l.cacheGen != f.gen || f.repState == nil {
		return false
	}
	return l.repStates[f.eKey] == f.repState && f.repState.epoch == f.repEpoch
}

// Caller holds l.cacheMu.
func (l *Loader) applyCacheOutcomeLocked(f *inflightCall, res flightResult) {
	if f.detached.Load() || res.policy.admission == cacheAdmitNone {
		return
	}
	now := l.clockNow()
	if f.fromL1b {
		if res.err == nil && res.canonical != nil && res.policy.admission == cacheAdmitFresh {
			l.decoded.put(f.dKey, res.canonical, res.policy.expiresAt, now, l.gcRepStateLocked)
		}
		return
	}
	switch res.policy.admission {
	case cacheAdmitFresh:
		if res.err == nil && res.canonical != nil {
			l.decoded.put(f.dKey, res.canonical, res.policy.expiresAt, now, l.gcRepStateLocked)
			if len(res.encoded) > 0 {
				l.encoded.put(f.eKey, res.encoded, res.policy.expiresAt, now, f.repEpoch, l.gcRepStateLocked)
			}
		}
	case cacheAdmitStaleImmediately, cacheAdmitNoStore:
		l.decoded.deleteByEncodedKey(f.eKey)
		l.encoded.delete(f.eKey)
	case cacheAdmitNone:
	}
}

// Caller holds l.cacheMu.
func (l *Loader) releaseRepFlightLocked(f *inflightCall) {
	if f.repState.activeCount > 0 {
		f.repState.activeCount--
	}
	l.gcRepStateLocked(f.eKey)
}

// Caller holds l.cacheMu.
func (l *Loader) gcRepStateLocked(eKey encodedCacheKey) {
	st := l.repStates[eKey]
	if st == nil || st.activeCount > 0 {
		return
	}
	if l.decoded.hasEncodedKey(eKey) || l.encoded.hasKey(eKey) {
		return
	}
	delete(l.repStates, eKey)
}

func buildHopRequest(ctx context.Context, u *url.URL, userAgent string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errInvalidURL()
	}
	applyPlatformRequestHeaders(req, userAgent)
	return req, nil
}

func closeRespBody(resp *http.Response, drain bool) {
	if resp == nil || resp.Body == nil {
		return
	}
	if drain {
		_, _ = io.CopyN(io.Discard, resp.Body, respDrainCap)
	}
	_ = resp.Body.Close()
}

func isRedirectStatus(code int) bool {
	switch code {
	case http.StatusMovedPermanently,
		http.StatusFound,
		http.StatusSeeOther,
		http.StatusTemporaryRedirect,
		http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

// hasSchemeAuthorityPrefix reports whether raw starts with a valid RFC 3986
// §3.1 scheme followed by "://" before any path, query, or fragment delimiter.
func hasSchemeAuthorityPrefix(raw string) bool {
	idx := strings.Index(raw, "://")
	if idx <= 0 {
		return false
	}
	if !isASCIIAlpha(raw[0]) {
		return false
	}
	for i := 1; i < idx; i++ {
		b := raw[i]
		if !isASCIIAlpha(b) && (b < '0' || b > '9') && b != '+' && b != '-' && b != '.' {
			return false
		}
	}
	return true
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func parseRedirectLocation(base *url.URL, rawLoc string) (*url.URL, error) {
	if base == nil || rawLoc == "" || strings.TrimSpace(rawLoc) != rawLoc {
		return nil, errInvalidURL()
	}
	for i := range len(rawLoc) {
		if rawLoc[i] <= 0x1f || rawLoc[i] == 0x7f {
			return nil, errInvalidURL()
		}
	}
	if hasSchemeAuthorityPrefix(rawLoc) {
		if err := validateRawAuthority(rawLoc); err != nil {
			return nil, err
		}
	} else if strings.HasPrefix(rawLoc, "//") {
		if err := validateRawAuthority(base.Scheme + ":" + rawLoc); err != nil {
			return nil, err
		}
	}
	ref, err := url.Parse(rawLoc)
	if err != nil {
		return nil, errInvalidURL()
	}
	resolved := base.ResolveReference(ref)
	return canonicalizeParsedURL(resolved)
}

func (l *Loader) roundTripSingleHop(req *http.Request, hopURL *url.URL) (*http.Response, *url.URL, bool, error) {
	resp, err := l.transport.RoundTrip(req)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		var tlsErr tls.RecordHeaderError
		if errors.As(err, &tlsErr) && string(tlsErr.RecordHeader[:]) == "HTTP/" {
			return nil, nil, false, http.ErrSchemeMismatch
		}
		return nil, nil, false, err
	}
	if resp == nil {
		return nil, nil, false, errNilResponse
	}
	if resp.Body == nil {
		if resp.ContentLength > 0 {
			return nil, nil, false, errNilResponseBody
		}
		resp.Body = http.NoBody
	}
	landedURL, implicitRedirect, err := l.validateLandedURL(resp, hopURL)
	if err != nil {
		closeRespBody(resp, false)
		return nil, nil, false, err
	}
	return resp, landedURL, implicitRedirect, nil
}

func (l *Loader) validateLandedURL(resp *http.Response, hopURL *url.URL) (*url.URL, bool, error) {
	if resp.Request == nil || resp.Request.URL == nil {
		return hopURL, false, nil
	}
	cand, err := canonicalizeParsedURL(resp.Request.URL)
	if err != nil {
		return nil, false, errInvalidURL()
	}
	if cand.String() == hopURL.String() {
		return hopURL, false, nil
	}
	if hopURL.Scheme == "https" && cand.Scheme != "https" {
		return nil, false, errInvalidURL()
	}
	if err := validateURLHostPolicy(cand, l.cfg.hostPolicy); err != nil {
		return nil, false, err
	}
	return cand, true, nil
}

func (l *Loader) doGetWithRedirects(reqCtx context.Context, initialURL *url.URL) (*http.Response, time.Time, time.Time, bool, error) {
	curURL := initialURL
	followedRedirect := false
	for hops := 0; ; hops++ {
		if err := reqCtx.Err(); err != nil {
			return nil, time.Time{}, time.Time{}, false, err
		}
		req, err := buildHopRequest(reqCtx, curURL, l.cfg.userAgent)
		if err != nil {
			return nil, time.Time{}, time.Time{}, false, err
		}
		hopReqTime := l.clockNow()
		resp, landedURL, implicitRedirect, err := l.roundTripSingleHop(req, curURL)
		if err != nil {
			return nil, time.Time{}, time.Time{}, false, err
		}
		hopRespTime := l.clockNow()
		followedRedirect = followedRedirect || implicitRedirect
		if err := reqCtx.Err(); err != nil {
			closeRespBody(resp, false)
			return nil, time.Time{}, time.Time{}, false, err
		}
		loc := resp.Header.Get("Location")
		if !isRedirectStatus(resp.StatusCode) || loc == "" {
			return resp, hopReqTime, hopRespTime, followedRedirect, nil
		}
		closeRespBody(resp, true)
		if hops >= maxRedirects {
			return nil, time.Time{}, time.Time{}, false, errTooManyRedirects
		}
		nextURL, err := parseRedirectLocation(landedURL, loc)
		if err != nil {
			return nil, time.Time{}, time.Time{}, false, err
		}
		if landedURL.Scheme == "https" && nextURL.Scheme != "https" {
			return nil, time.Time{}, time.Time{}, false, errInvalidURL()
		}
		if err := validateURLHostPolicy(nextURL, l.cfg.hostPolicy); err != nil {
			return nil, time.Time{}, time.Time{}, false, err
		}
		followedRedirect = true
		curURL = nextURL
	}
}
