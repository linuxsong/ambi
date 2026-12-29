package netimage

import (
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	defaultTimeout               = 30 * time.Second
	defaultResponseHeaderTimeout = 15 * time.Second
	defaultMaxConcurrent         = 6
	defaultMaxConcurrentPerHost  = 4
	defaultDecodedCacheBytes     = 64 << 20
	defaultEncodedCacheBytes     = 16 << 20
	defaultUserAgent             = "ambi/0"
	defaultAcceptHeader          = "image/webp,image/png,image/jpeg,image/gif,image/bmp,image/tiff"
)

// HostPolicy controls which destination hosts a Loader permits for HTTP(S)
// image requests. Unknown non-zero values normalize fail-closed to
// HostPolicyPublicOnly.
type HostPolicy uint8

const (
	// HostPolicyAny allows any valid HTTP(S) host, including loopback and
	// private network addresses. It is the zero-value default.
	HostPolicyAny HostPolicy = iota
	// HostPolicyPublicOnly permits only public routable hosts and blocks
	// loopback, private, link-local, documentation, reserved, non-ASCII, and
	// WHATWG numeric IPv4 hostnames.
	HostPolicyPublicOnly
)

// String returns the canonical string name of p.
func (p HostPolicy) String() string {
	switch p {
	case HostPolicyAny:
		return "HostPolicyAny"
	case HostPolicyPublicOnly:
		return "HostPolicyPublicOnly"
	default:
		return "HostPolicy(" + strconv.Itoa(int(p)) + ")"
	}
}

// Options configures a Loader created with New.
type Options struct {
	Transport            http.RoundTripper
	HostPolicy           HostPolicy
	Timeout              time.Duration
	MaxConcurrent        int
	MaxConcurrentPerHost int
	MaxConcurrentDecode  int
	DecodedCacheBytes    int // negative disables L1a decoded cache
	EncodedCacheBytes    int // negative disables L1b encoded cache
	UserAgent            string
}

// Request describes an image load request.
type Request struct {
	URL               string
	Version           string
	IgnoreOrientation bool
}

// LoadOption customizes a Request constructed by Loader.Load or ResourceURL.
type LoadOption func(*Request)

// WithVersion attaches an explicit cache-partition version key to the request.
func WithVersion(version string) LoadOption {
	return func(r *Request) {
		r.Version = version
	}
}

// WithEmbeddedOrientation controls whether embedded orientation metadata (such
// as JPEG EXIF orientation 1..8) is applied during decoding. Embedded
// orientation is enabled by default; pass false to disable it.
func WithEmbeddedOrientation(enabled bool) LoadOption {
	return func(r *Request) {
		r.IgnoreOrientation = !enabled
	}
}

type normalizedOptions struct {
	hostPolicy            HostPolicy
	timeout               time.Duration
	responseHeaderTimeout time.Duration
	maxConcurrent         int
	maxConcurrentPerHost  int
	maxConcurrentDecode   int
	decodedCacheBytes     int
	encodedCacheBytes     int
	userAgent             string
}

func normalizeOptions(opts Options) normalizedOptions {
	policy := opts.HostPolicy
	if policy != HostPolicyAny {
		policy = HostPolicyPublicOnly
	}

	timeout := defaultTimeout
	respHeaderTimeout := defaultResponseHeaderTimeout
	if opts.Timeout > 0 {
		timeout = opts.Timeout
		respHeaderTimeout = opts.Timeout
	}

	maxConc := opts.MaxConcurrent
	if maxConc <= 0 {
		maxConc = defaultMaxConcurrent
	}
	maxPerHost := opts.MaxConcurrentPerHost
	if maxPerHost <= 0 {
		maxPerHost = defaultMaxConcurrentPerHost
	}
	if maxPerHost > maxConc {
		maxPerHost = maxConc
	}

	maxDecode := opts.MaxConcurrentDecode
	if maxDecode <= 0 {
		maxDecode = max(1, min(2, runtime.GOMAXPROCS(0)-1))
	}

	decodedBytes := defaultDecodedCacheBytes
	if opts.DecodedCacheBytes < 0 {
		decodedBytes = 0
	} else if opts.DecodedCacheBytes > 0 {
		decodedBytes = opts.DecodedCacheBytes
	}

	encodedBytes := defaultEncodedCacheBytes
	if opts.EncodedCacheBytes < 0 {
		encodedBytes = 0
	} else if opts.EncodedCacheBytes > 0 {
		encodedBytes = opts.EncodedCacheBytes
	}

	ua := opts.UserAgent
	if ua == "" {
		ua = defaultUserAgent
	}

	return normalizedOptions{
		hostPolicy:            policy,
		timeout:               timeout,
		responseHeaderTimeout: respHeaderTimeout,
		maxConcurrent:         maxConc,
		maxConcurrentPerHost:  maxPerHost,
		maxConcurrentDecode:   maxDecode,
		decodedCacheBytes:     decodedBytes,
		encodedCacheBytes:     encodedBytes,
		userAgent:             ua,
	}
}

func errInvalidURL() error {
	return fmt.Errorf("netimage: invalid url: %w", fs.ErrInvalid)
}

func canonicalizeURL(rawURL string) (*url.URL, string, error) {
	if rawURL == "" || strings.TrimSpace(rawURL) != rawURL {
		return nil, "", errInvalidURL()
	}
	if err := validateRawAuthority(rawURL); err != nil {
		return nil, "", err
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", errInvalidURL()
	}
	norm, err := canonicalizeParsedURL(parsed)
	if err != nil {
		return nil, "", err
	}
	return norm, norm.String(), nil
}

// validateRawAuthority inspects the raw authority segment before url.Parse so
// malformed percent-escapes, backslashes, control characters, or whitespace
// embedded in the authority are rejected explicitly.
func validateRawAuthority(rawURL string) error {
	idx := strings.Index(rawURL, "://")
	if idx <= 0 {
		return errInvalidURL()
	}
	rest := rawURL[idx+3:]
	end := strings.IndexAny(rest, "/?#")
	auth := rest
	if end >= 0 {
		auth = rest[:end]
	}
	if auth == "" {
		return errInvalidURL()
	}
	for i := range len(auth) {
		b := auth[i]
		if b <= 0x20 || b == 0x7f || b == '\\' || b == '%' || b == '@' {
			return errInvalidURL()
		}
	}
	return nil
}

func canonicalizeParsedURL(u *url.URL) (*url.URL, error) {
	if u == nil {
		return nil, errInvalidURL()
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, errInvalidURL()
	}
	if u.Opaque != "" || u.User != nil || u.Host == "" {
		return nil, errInvalidURL()
	}
	if hasDisallowedHostBytes(u.Host) {
		return nil, errInvalidURL()
	}

	rawHost, rawPort, isBracketed, ok := splitCanonicalHostPort(u.Host)
	if !ok {
		return nil, errInvalidURL()
	}
	normHost, ok := normalizeCanonicalHost(rawHost, isBracketed)
	if !ok {
		return nil, errInvalidURL()
	}
	portNum, hasPort, ok := parseCanonicalPort(rawPort)
	if !ok {
		return nil, errInvalidURL()
	}

	cp := *u
	cp.Scheme = scheme
	cp.Fragment = ""
	cp.RawFragment = ""
	cp.Host = buildCanonicalHost(scheme, normHost, portNum, hasPort)
	return &cp, nil
}

func hasDisallowedHostBytes(s string) bool {
	for i := range len(s) {
		b := s[i]
		if b <= 0x20 || b == 0x7f || b == '\\' || b == '%' {
			return true
		}
	}
	return false
}

func splitCanonicalHostPort(hostport string) (host, rawPort string, isBracketed, ok bool) {
	if strings.HasPrefix(hostport, "[") {
		end := strings.IndexByte(hostport, ']')
		if end <= 1 {
			return "", "", false, false
		}
		host = hostport[1:end]
		rest := hostport[end+1:]
		if rest == "" {
			return host, "", true, true
		}
		if !strings.HasPrefix(rest, ":") {
			return "", "", false, false
		}
		return host, rest[1:], true, true
	}
	if strings.ContainsAny(hostport, "[]") {
		return "", "", false, false
	}
	colon := strings.IndexByte(hostport, ':')
	if colon < 0 {
		return hostport, "", false, true
	}
	if strings.IndexByte(hostport[colon+1:], ':') >= 0 {
		return "", "", false, false
	}
	return hostport[:colon], hostport[colon+1:], false, true
}

func normalizeCanonicalHost(rawHost string, isBracketed bool) (string, bool) {
	if rawHost == "" {
		return "", false
	}
	if isBracketed {
		addr, err := netip.ParseAddr(rawHost)
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", false
		}
		return addr.String(), true
	}
	norm := strings.TrimSuffix(rawHost, ".")
	if norm == "" || strings.HasPrefix(norm, ".") || strings.HasSuffix(norm, ".") || strings.Contains(norm, "..") {
		return "", false
	}
	return strings.ToLower(norm), true
}

func parseCanonicalPort(rawPort string) (portNum int, hasPort, ok bool) {
	if rawPort == "" {
		return 0, false, true
	}
	var n int
	for i := range len(rawPort) {
		c := rawPort[i]
		if c < '0' || c > '9' {
			return 0, false, false
		}
		n = n*10 + int(c-'0')
		if n > 65535 {
			return 0, false, false
		}
	}
	if n == 0 {
		return 0, false, false
	}
	return n, true, true
}

func buildCanonicalHost(scheme, normHost string, portNum int, hasPort bool) string {
	isDefaultPort := (scheme == "http" && portNum == 80) || (scheme == "https" && portNum == 443)
	if !hasPort || isDefaultPort {
		if strings.ContainsRune(normHost, ':') {
			return "[" + normHost + "]"
		}
		return normHost
	}
	return net.JoinHostPort(normHost, strconv.Itoa(portNum))
}

func urlOrigin(u *url.URL) string {
	if u == nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
