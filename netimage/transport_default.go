//go:build !js || !wasm

package netimage

import (
	"crypto/tls"
	"net"
	"net/http"
	"net/url"
	"time"
)

const defaultTransportSupportsPublicHostPolicy = true

func newDefaultTransport(cfg normalizedOptions) *http.Transport {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	if cfg.hostPolicy != HostPolicyAny {
		dialer.Control = controlPublicIPOnly
	}
	policy := cfg.hostPolicy
	tr := baseDefaultTransport()
	tr.Proxy = func(req *http.Request) (*url.URL, error) {
		return resolveEnvProxy(readEnvProxySnapshot(), req.URL, policy)
	}
	tr.DialContext = dialer.DialContext
	tr.DialTLSContext = nil
	tr.ForceAttemptHTTP2 = true
	tr.MaxIdleConns = max(32, cfg.maxConcurrent*4)
	tr.MaxIdleConnsPerHost = max(6, cfg.maxConcurrentPerHost)
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ResponseHeaderTimeout = cfg.responseHeaderTimeout
	tr.IdleConnTimeout = 60 * time.Second
	tr.ExpectContinueTimeout = 1 * time.Second
	return tr
}

func baseDefaultTransport() *http.Transport {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok || base == nil {
		return &http.Transport{}
	}
	// Clone first so stdlib deep copies (TLSClientConfig, HTTP2, Protocols,
	// TLSNextProto, ProxyConnectHeader) and onceSetNextProtoDefaults run
	// race-free, then allowlist-project only non-dialer fields onto a fresh
	// Transport so custom Dial/DialTLS/DialTLSContext hooks are never inherited.
	cloned := base.Clone()
	var tlsNextProto map[string]func(string, *tls.Conn) http.RoundTripper
	if cloned.TLSNextProto != nil && len(cloned.TLSNextProto) == 0 {
		// Preserve Go's documented non-nil empty map HTTP/2 opt-out; drop any
		// non-empty map (such as pre-wired "h2" stubs) so ForceAttemptHTTP2
		// initializes a clean h2Transport bound to this transport's DialContext.
		tlsNextProto = make(map[string]func(string, *tls.Conn) http.RoundTripper)
	}
	return &http.Transport{
		OnProxyConnectResponse: cloned.OnProxyConnectResponse,
		TLSClientConfig:        cloned.TLSClientConfig,
		DisableKeepAlives:      cloned.DisableKeepAlives,
		DisableCompression:     cloned.DisableCompression,
		MaxConnsPerHost:        cloned.MaxConnsPerHost,
		TLSNextProto:           tlsNextProto,
		ProxyConnectHeader:     cloned.ProxyConnectHeader,
		GetProxyConnectHeader:  cloned.GetProxyConnectHeader,
		MaxResponseHeaderBytes: cloned.MaxResponseHeaderBytes,
		WriteBufferSize:        cloned.WriteBufferSize,
		ReadBufferSize:         cloned.ReadBufferSize,
		HTTP2:                  cloned.HTTP2,
		Protocols:              cloned.Protocols,
	}
}

func applyPlatformRequestHeaders(req *http.Request, userAgent string) {
	req.Header.Set("Accept", defaultAcceptHeader)
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
}
