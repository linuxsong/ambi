package ui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultImageHTTPTimeout       = 30 * time.Second
	defaultImageHTTPMaxConcurrent = 6
	defaultImageHTTPMaxPerHost    = 4
	defaultImageEncodedCacheBytes = 16 << 20
	defaultImageHTTPUserAgent     = "ambi/0"
	defaultImageHTTPAccept        = "image/webp,image/png,image/jpeg,image/gif,image/bmp,image/tiff,image/svg+xml;q=0.9,*/*;q=0.8"
	maxImageHTTPRedirects         = 10
	maxCacheAgeSeconds            = int64(math.MaxInt64 / time.Second)
)

// ImageHTTPOptions configures ImageURL requests for an application.
// Zero fields use the framework defaults.
type ImageHTTPOptions struct {
	// Transport overrides the default isolated HTTP transport (for example
	// to adjust MaxIdleConnsPerHost, Proxy, TLSClientConfig, timeouts, or
	// attach a disk-cache middleware). On js/wasm, connection pooling is
	// managed by the browser Fetch API.
	Transport http.RoundTripper

	// Timeout limits one HTTP image load from network-lane dispatch through
	// reading the full response body (default 30s; does not include queue wait).
	Timeout time.Duration

	// MaxConcurrent limits simultaneous HTTP image reads across all hosts
	// (default 6).
	MaxConcurrent int

	// MaxConcurrentPerHost limits simultaneous HTTP image reads to one
	// scheme+host origin (default 4).
	MaxConcurrentPerHost int

	// EncodedCacheBytes sets the in-memory LRU budget for cacheable remote
	// encoded bytes (default 16 MiB; negative disables it).
	EncodedCacheBytes int

	// UserAgent sets the desktop User-Agent header (default "ambi/0";
	// ignored on js/wasm where Fetch forbids modifying User-Agent).
	UserAgent string
}

// SetImageHTTPOptions configures HTTP image loading for the application.
// It applies to future ImageURL requests and updates concurrency and cache
// limits immediately.
func (a *App) SetImageHTTPOptions(options ImageHTTPOptions) {
	a.imageHTTP = options
	if a.images != nil {
		a.images.setHTTPOptions(options)
	}
}

type normalizedImageHTTPOptions struct {
	transport         http.RoundTripper
	timeout           time.Duration
	maxConcurrent     int
	maxPerHost        int
	encodedCacheBytes int
	userAgent         string
}

func normalizeImageHTTPOptions(options ImageHTTPOptions) normalizedImageHTTPOptions {
	out := normalizedImageHTTPOptions{
		transport:         options.Transport,
		timeout:           options.Timeout,
		maxConcurrent:     options.MaxConcurrent,
		maxPerHost:        options.MaxConcurrentPerHost,
		encodedCacheBytes: options.EncodedCacheBytes,
		userAgent:         options.UserAgent,
	}
	if out.timeout <= 0 {
		out.timeout = defaultImageHTTPTimeout
	}
	if out.maxConcurrent <= 0 {
		out.maxConcurrent = defaultImageHTTPMaxConcurrent
	}
	if out.maxPerHost <= 0 {
		out.maxPerHost = defaultImageHTTPMaxPerHost
	}
	if out.maxPerHost > out.maxConcurrent {
		out.maxPerHost = out.maxConcurrent
	}
	switch {
	case out.encodedCacheBytes < 0:
		out.encodedCacheBytes = 0
	case out.encodedCacheBytes == 0:
		out.encodedCacheBytes = defaultImageEncodedCacheBytes
	}
	if out.userAgent == "" {
		out.userAgent = defaultImageHTTPUserAgent
	}
	return out
}

type imageHTTPConfig struct {
	client    *http.Client
	timeout   time.Duration
	userAgent string
}

type imageHTTPSettings struct {
	ownedTransport *http.Transport
	cfg            *imageHTTPConfig
}

func (s *imageHTTPSettings) closeIdleOwned() {
	if s.ownedTransport != nil {
		s.ownedTransport.CloseIdleConnections()
	}
}

func (s *imageHTTPSettings) configure(options ImageHTTPOptions) normalizedImageHTTPOptions {
	norm := normalizeImageHTTPOptions(options)
	s.closeIdleOwned()
	s.ownedTransport = nil
	rt := norm.transport
	if rt == nil {
		owned := newDefaultImageHTTPTransport(norm.maxConcurrent, norm.maxPerHost)
		s.ownedTransport = owned
		rt = owned
	}
	s.cfg = &imageHTTPConfig{
		client: &http.Client{
			Transport:     rt,
			CheckRedirect: checkImageHTTPRedirect,
		},
		timeout:   norm.timeout,
		userAgent: norm.userAgent,
	}
	return norm
}

func checkImageHTTPRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxImageHTTPRedirects {
		return fmt.Errorf("ui: image HTTP redirect: stopped after %d redirects", maxImageHTTPRedirects)
	}
	u := req.URL
	if u == nil {
		return fmt.Errorf("ui: image HTTP redirect: %w", fs.ErrInvalid)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Opaque != "" || u.User != nil || u.Hostname() == "" {
		return fmt.Errorf("ui: image HTTP redirect target: %w", fs.ErrInvalid)
	}
	if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && scheme == "http" {
		return fmt.Errorf("ui: image HTTP redirect downgraded to http: %w", fs.ErrInvalid)
	}
	// Strip Referer and sensitive headers so signed URL tokens or credentials
	// never leak across redirect hops (Go's refererForURL forwards full URLs on
	// same-scheme redirects).
	req.Header.Del("Referer")
	req.Header.Del("Cookie")
	req.Header.Del("Cookie2")
	req.Header.Del("Authorization")
	req.Header.Del("Proxy-Authorization")
	return nil
}

func readHTTPImage(ctx context.Context, cfg *imageHTTPConfig, rawURL string) (imageReadResult, error) {
	if err := ctx.Err(); err != nil {
		return imageReadResult{}, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, cfg.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return imageReadResult{}, fmt.Errorf("ui: image HTTP request: %w", fs.ErrInvalid)
	}
	configureImageHTTPRequest(req, cfg.userAgent)

	resp, err := cfg.client.Do(req)
	if err != nil {
		return imageReadResult{}, classifyImageHTTPError(ctx, reqCtx, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.CopyN(io.Discard, resp.Body, 2<<10)
		return imageReadResult{}, &ImageHTTPError{StatusCode: resp.StatusCode, Status: resp.Status}
	}
	if resp.ContentLength > maxImageEncodedBytes {
		return imageReadResult{}, ErrImageTooLarge
	}

	policy := parseImageHTTPCachePolicy(resp.Header)
	data, err := readBoundedImageStream(reqCtx, resp.Body, resp.ContentLength, 512<<10)
	if err != nil {
		return imageReadResult{}, classifyImageHTTPError(ctx, reqCtx, err)
	}

	return imageReadResult{
		bytes:      data,
		noStore:    policy.noStore,
		skipEncLRU: policy.skipEncLRU,
		hasMaxAge:  policy.hasMaxAge,
		maxAge:     policy.maxAge,
	}, nil
}

func classifyImageHTTPError(parentCtx, reqCtx context.Context, err error) error {
	if pErr := parentCtx.Err(); pErr != nil {
		return pErr
	}
	if errors.Is(err, ErrImageTooLarge) || errors.Is(err, image.ErrFormat) {
		return err
	}
	if errors.Is(reqCtx.Err(), context.DeadlineExceeded) && !errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("ui: image HTTP timeout: %w: %w", context.DeadlineExceeded, err)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() && !errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("ui: image HTTP timeout: %w: %w", context.DeadlineExceeded, err)
	}
	return err
}

type imageHTTPCachePolicy struct {
	noStore    bool
	skipEncLRU bool
	hasMaxAge  bool
	maxAge     time.Duration
}

func parseImageHTTPCachePolicy(header http.Header) imageHTTPCachePolicy {
	var policy imageHTTPCachePolicy
	var maxAgeSeconds int64
	hasMaxAge := false
	for _, value := range header.Values("Cache-Control") {
		for _, part := range strings.Split(value, ",") {
			directive := strings.TrimSpace(part)
			if directive == "" {
				continue
			}
			name, arg, hasArg := strings.Cut(directive, "=")
			name = strings.ToLower(strings.TrimSpace(name))
			switch name {
			case "no-store":
				policy.noStore = true
				policy.skipEncLRU = true
			case "no-cache":
				policy.skipEncLRU = true
			case "max-age":
				if !hasArg {
					policy.skipEncLRU = true
					continue
				}
				arg = strings.TrimSpace(arg)
				if len(arg) >= 2 && arg[0] == '"' && arg[len(arg)-1] == '"' {
					arg = arg[1 : len(arg)-1]
				}
				secs, err := strconv.ParseInt(arg, 10, 64)
				if err != nil || secs <= 0 {
					policy.skipEncLRU = true
					continue
				}
				if !hasMaxAge || secs < maxAgeSeconds {
					maxAgeSeconds = secs
					hasMaxAge = true
				}
			}
		}
	}
	var ageSeconds int64
	if ageHeader := strings.TrimSpace(header.Get("Age")); ageHeader != "" {
		parsed, err := strconv.ParseInt(ageHeader, 10, 64)
		if errors.Is(err, strconv.ErrRange) {
			policy.skipEncLRU = true
		} else if err == nil && parsed > 0 {
			ageSeconds = parsed
		}
	}
	if policy.skipEncLRU || !hasMaxAge {
		return policy
	}
	remaining := maxAgeSeconds - ageSeconds
	if remaining <= 0 {
		policy.skipEncLRU = true
		return policy
	}
	if remaining > maxCacheAgeSeconds {
		remaining = maxCacheAgeSeconds
	}
	policy.hasMaxAge = true
	policy.maxAge = time.Duration(remaining) * time.Second
	return policy
}

func readFetchImage(ctx context.Context, source ImageSource) (imageReadResult, error) {
	if err := ctx.Err(); err != nil {
		return imageReadResult{}, err
	}
	fetcher := source.key.fetcher
	if fetcher == nil && source.input != nil {
		fetcher = source.input.fetcher
	}
	if fetcher == nil {
		return imageReadResult{}, fmt.Errorf("ui: image fetcher: %w", fs.ErrInvalid)
	}
	rc, err := fetcher.FetchImage(ctx, source.key.name)
	if ctxErr := ctx.Err(); ctxErr != nil {
		if rc != nil {
			_ = rc.Close()
		}
		return imageReadResult{}, ctxErr
	}
	if err != nil {
		return imageReadResult{}, fmt.Errorf("ui: fetch image %q: %w", source.key.name, err)
	}
	if rc == nil {
		return imageReadResult{}, fmt.Errorf("ui: fetch image %q: nil reader: %w", source.key.name, fs.ErrInvalid)
	}
	defer rc.Close()
	data, err := readBoundedImageStream(ctx, rc, -1, 512<<10)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return imageReadResult{}, ctxErr
		}
		if errors.Is(err, ErrImageTooLarge) || errors.Is(err, image.ErrFormat) {
			return imageReadResult{}, err
		}
		return imageReadResult{}, fmt.Errorf("ui: fetch image %q: %w", source.key.name, err)
	}
	return imageReadResult{bytes: data}, nil
}
